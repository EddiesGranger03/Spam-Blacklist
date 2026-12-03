// Package search là index tìm một phần giá trị ("vinfast", "0901") cho trang admin. DB chỉ giữ bản mã nên không tìm một phần
// được; index giải mã giá trị vào RAM của server và không bao giờ ghi chúng ra đĩa, log hay Redis. Đường check không dùng gói này.
//
// Cấu trúc: base (các chunk bất biến, theo id tăng dần) + lớp thay đổi lấy từ change_log (dirty: hash đã đổi sau khi dựng base,
// dòng base và look có hash đó bị bỏ qua; delta: trạng thái hiện tại của các hash đó). Lớp thay đổi quá lớn thì dựng lại base.
package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"vsf/internal/lookalike"
	"vsf/internal/model"
)

const (
	chunkRows   = 1 << 16
	scanBatch   = 20_000
	changeBatch = 5_000
	pollEvery   = 2 * time.Second
	maxStale    = 12 * time.Hour // change_log giữ 24 giờ: mất đồng bộ lâu hơn mức này thì dựng lại
)

// Source là phần của store mà index cần.
type Source interface {
	Head(ctx context.Context) (xid string, seq int64, err error)
	ChangesSince(ctx context.Context, afterXID string, afterSeq int64, limit int) ([]model.Change, error)
	SearchRowsAfter(ctx context.Context, afterID int64, limit int) ([]model.SearchRow, error)
	SearchRowsByHash(ctx context.Context, hashes []int64) ([]model.SearchRow, error)
}

// errTooLarge: bảng vượt maxRows, index tắt và trang admin quay về tìm chính xác.
var errTooLarge = errors.New("search: table is larger than SEARCH_INDEX_MAX_ROWS")

// chunk giữ tối đa chunkRows dòng. text là các giá trị viết thường, mỗi giá trị kết thúc bằng '\n'; ends[i] là vị trí sau '\n' của dòng i.
type chunk struct {
	text   []byte
	ends   []uint32
	ids    []int64
	hashes []int64
	meta   []uint8
}

func (c *chunk) add(r model.SearchRow) {
	c.put(r, strings.ToLower(r.Value), metaOf(r.Type, r.Status, r.Category))
}

// addLook thêm r vào chunk "nhìn giống" (text là skeleton của host), chỉ khi host có thể là chữ giả: có punycode, hoặc có 0/1.
func (c *chunk) addLook(r model.SearchRow) {
	if r.Type != "url" {
		return
	}

	host := strings.ToLower(r.Value)
	if i := strings.IndexAny(host, "/?"); i >= 0 {
		host = host[:i]
	}

	m := metaOf(r.Type, r.Status, r.Category)

	if strings.Contains(host, "xn--") {
		m |= metaPuny
	} else if !strings.ContainsAny(host, "01") {
		return
	}

	c.put(r, lookFold(host), m)
}

// looseFold gộp thêm в và н (Cyrillic, skeleton là chữ hoa nhỏ ʙ, ʜ) với b và h, và i = l vì "1" có skeleton là "l" nhưng cũng hay
// thay "i" (v1etcombank). Rộng hơn CheckHost: ở đây chỉ để tìm, ra thừa vài dòng không sao.
var looseFold = strings.NewReplacer("ʙ", "b", "ʜ", "h", "i", "l")

// lookFold đưa host (hoặc một phần host) về dạng so khớp của chunk "nhìn giống".
func lookFold(host string) string { return looseFold.Replace(lookalike.Skeleton(host)) }

// lookNeedle đổi chuỗi tìm sang dạng của chunk "nhìn giống". Rỗng nếu không nên tìm kiểu này: quá ngắn, có path, không có chữ cái.
func lookNeedle(s string) string {
	if utf8.RuneCountInString(s) < 3 || strings.ContainsAny(s, "/?") || !strings.ContainsFunc(s, unicode.IsLetter) {
		return ""
	}

	return lookFold(s)
}

func (c *chunk) put(r model.SearchRow, text string, meta uint8) {
	c.text = append(append(c.text, text...), '\n')
	c.ends = append(c.ends, uint32(len(c.text))) // #nosec G115 -- 65536 dòng, mỗi giá trị vài KB: dưới 4 GiB
	c.ids = append(c.ids, r.ID)
	c.hashes = append(c.hashes, r.Hash)
	c.meta = append(c.meta, meta)
}

// metaPuny (chỉ ở chunk "nhìn giống"): host có label punycode.
const metaPuny = 1 << 7

// meta: bit 0 = phone, bit 1 = WHITELIST, bit 2-6 = 1 + vị trí trong model.Categories (0 = none), bit 7 = metaPuny.
func metaOf(typ, status, category string) uint8 {
	m := uint8(slices.Index(model.Categories, category)+1) << 2 // #nosec G115 -- vài category
	if typ == "phone" {
		m |= 1
	}

	if status == model.StatusWhitelist {
		m |= 2
	}

	return m
}

// Query là một lần tìm. Dòng khớp khi giá trị thỏa Phone (số điện thoại) hoặc URL (url), và thỏa bộ lọc.
type Query struct {
	URL         string // chuỗi con cần có trong URL; rỗng = không tìm URL
	Phone       string // chuỗi con cần có trong số E.164; bắt đầu bằng '+' nghĩa là tìm theo đầu số; rỗng = không tìm số
	Type        string
	Status      string
	Category    string
	Asc         bool
	mask, value uint8
}

func (q *Query) compile() {
	q.URL, q.Phone = strings.ToLower(q.URL), strings.ToLower(q.Phone)
	if strings.Contains(q.URL, "\n") || q.Type == "phone" {
		q.URL = ""
	}

	if strings.Contains(q.Phone, "\n") || q.Type == "url" {
		q.Phone = ""
	}

	if q.Status != "" {
		q.mask |= 2
		q.value |= metaOf("", q.Status, "")
	}

	if q.Category != "" {
		q.mask |= 0x7c
		q.value |= metaOf("", "", q.Category)
	}
}

// scan gọi emit(i) cho mỗi dòng khớp, theo thứ tự.
func (c *chunk) scan(q *Query, emit func(i int)) {
	switch {
	case q.URL == "" && q.Phone == "":
	case q.URL == "":
		c.find(q, q.Phone, 1, emit)
	case q.Phone == "":
		c.find(q, q.URL, 0, emit)
	default: // hai chuỗi khác nhau: hai lượt quét, trộn lại theo vị trí
		var hits []int

		c.find(q, q.URL, 0, func(i int) { hits = append(hits, i) })
		c.find(q, q.Phone, 1, func(i int) { hits = append(hits, i) })
		slices.Sort(hits)

		for _, i := range hits {
			emit(i)
		}
	}
}

// find tìm needle trong các dòng có bit loại bằng kind. bytes.Index chạy trên cả chunk nên nhanh hơn xét từng dòng nhiều lần.
func (c *chunk) find(q *Query, needle string, kind uint8, emit func(i int)) {
	n := []byte(needle)

	for pos, row := 0, 0; pos < len(c.text); {
		at := bytes.Index(c.text[pos:], n)
		if at < 0 {
			return
		}

		at += pos
		rest, _ := slices.BinarySearch(c.ends[row:], uint32(at)+1) // #nosec G115 -- at < len(text)
		row += rest

		if m := c.meta[row]; m&1 == kind && m&q.mask == q.value {
			emit(row)
		}

		pos = int(c.ends[row])
		row++
	}
}

// Index là index tìm kiếm. An toàn khi dùng đồng thời.
type Index struct {
	src     Source
	log     *slog.Logger
	maxRows int
	ready   atomic.Bool
	busy    chan struct{} // giới hạn số lượt tìm chạy cùng lúc, để trang admin không chiếm CPU của đường check

	mu     sync.RWMutex
	base   []*chunk
	look   []*chunk // skeleton của các host có thể là chữ giả; cùng thứ tự id với base
	dirty  map[int64]struct{}
	delta  map[int64][]model.SearchRow
	maxDel int

	// Chỉ vòng Run dùng.
	xid      string
	seq      int64
	built    time.Time
	lastSync time.Time
}

// New tạo index rỗng; Run dựng và giữ nó đồng bộ.
func New(src Source, log *slog.Logger, maxRows int) *Index {
	return &Index{src: src, log: log, maxRows: maxRows, maxDel: 100_000, busy: make(chan struct{}, 2)}
}

// Ready cho biết index đã dùng được chưa. Index nil (tắt) thì chưa.
func (x *Index) Ready() bool { return x != nil && x.ready.Load() }

// Search trả về id theo chiều q.Asc, chia hai nhóm không trùng nhau: exact là các dòng chứa đúng chuỗi tìm; similar là các URL có
// host chỉ NHÌN GIỐNG chuỗi tìm (đổi font, thay số). Dòng punycode khớp theo hình dạng luôn thuộc similar, kể cả khi bản mã
// punycode tình cờ chứa chuỗi tìm ("xn--vinfast-8fg.com"). O(tổng độ dài giá trị), chia cho tối đa một nửa số CPU.
func (x *Index) Search(ctx context.Context, q Query) (exact, similar []int64, err error) {
	select {
	case x.busy <- struct{}{}:
		defer func() { <-x.busy }()
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}

	q.compile()
	x.mu.RLock()
	defer x.mu.RUnlock()

	var d, dl chunk
	for _, rows := range x.delta {
		for _, r := range rows {
			d.add(r)
			dl.addLook(r)
		}
	}

	if exact, err = x.scan(ctx, &q, x.base, &d); err != nil {
		return nil, nil, err
	}

	if look := lookNeedle(q.URL); look != "" {
		lq := q
		lq.URL, lq.Phone = look, ""

		if similar, err = x.scan(ctx, &lq, x.look, &dl); err != nil {
			return nil, nil, err
		}

		lq.mask |= metaPuny
		lq.value |= metaPuny

		puny, err := x.scan(ctx, &lq, x.look, &dl)
		if err != nil {
			return nil, nil, err
		}

		if !strings.Contains(q.URL, "xn--") {
			exact = minus(exact, puny)
		}

		similar = minus(similar, exact)
	}

	if !q.Asc {
		slices.Reverse(exact)
		slices.Reverse(similar)
	}

	return exact, similar, nil
}

// minus trả về các phần tử của a không có trong b. Cả hai tăng dần.
func minus(a, b []int64) []int64 {
	out := a[:0]

	for _, v := range a {
		for len(b) > 0 && b[0] < v {
			b = b[1:]
		}

		if len(b) == 0 || b[0] != v {
			out = append(out, v)
		}
	}

	return out
}

// scan quét các chunk của base (bỏ dòng dirty) và chunk delta, trả về id tăng dần. Người gọi giữ x.mu.
func (x *Index) scan(ctx context.Context, q *Query, base []*chunk, delta *chunk) ([]int64, error) {
	parts := make([][]int64, len(base))

	var (
		next atomic.Int64
		wg   sync.WaitGroup
	)

	for range min(len(base), max(1, runtime.GOMAXPROCS(0)/2)) {
		wg.Go(func() {
			for ctx.Err() == nil {
				n := int(next.Add(1)) - 1
				if n >= len(base) {
					return
				}

				c := base[n]
				c.scan(q, func(i int) {
					if len(x.dirty) > 0 {
						if _, ok := x.dirty[c.hashes[i]]; ok {
							return
						}
					}

					parts[n] = append(parts[n], c.ids[i])
				})
			}
		})
	}

	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ids := slices.Concat(parts...)
	before := len(ids)
	delta.scan(q, func(i int) { ids = append(ids, delta.ids[i]) })

	if len(ids) > before {
		slices.Sort(ids)
	}

	return ids, nil
}

// Run dựng index rồi bám theo change_log cho tới khi ctx bị hủy. Lỗi DB thì giữ bản đang có và thử lại.
func (x *Index) Run(ctx context.Context) {
	for wait := time.Duration(0); ; wait = pollEvery {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}

		err := x.step(ctx)

		switch {
		case err == nil || ctx.Err() != nil:
		case errors.Is(err, errTooLarge):
			x.ready.Store(false)
			x.mu.Lock()
			x.base, x.look, x.dirty, x.delta = nil, nil, nil, nil
			x.mu.Unlock()
			x.log.Warn("search index disabled: partial search is off, exact search still works", "err", err, "max_rows", x.maxRows)

			return
		default:
			x.log.Error("search index sync failed; retrying", "err", err)
		}
	}
}

// step dựng base nếu cần, nếu không thì áp các thay đổi mới.
func (x *Index) step(ctx context.Context) error {
	if x.built.IsZero() || time.Since(x.lastSync) > maxStale {
		return x.build(ctx)
	}

	if len(x.dirty) > x.maxDel {
		// Đang import hàng loạt: chờ change_log đứng yên (hoặc 5 phút) rồi dựng lại một lần, thay vì dựng lại liên tục.
		xid, seq, err := x.src.Head(ctx)
		if err != nil {
			return err
		}

		if quiet := xid == x.xid && seq == x.seq; quiet || time.Since(x.built) > 5*time.Minute {
			return x.build(ctx)
		}

		x.xid, x.seq, x.lastSync = xid, seq, time.Now() // base mới sẽ đọc lại cả bảng nên bỏ qua các thay đổi này được

		return nil
	}

	if err := x.sync(ctx); err != nil {
		return err
	}

	x.ready.Store(true) // cả khi build đã xong nhưng lần sync ngay sau nó bị lỗi

	return nil
}

// build đọc cả bảng thành base mới. Con trỏ lấy TRƯỚC khi đọc, nên mọi thay đổi trong lúc đọc sẽ được áp lại sau đó.
func (x *Index) build(ctx context.Context) error {
	start := time.Now()

	xid, seq, err := x.src.Head(ctx)
	if err != nil {
		return err
	}

	var (
		base, look []*chunk

		cur   = &chunk{}
		curL  = &chunk{}
		after int64
		total int
	)

	flush := func(to *[]*chunk, cur *chunk) {
		// Cắt phần thừa do append để index không giữ RAM gấp đôi.
		*to = append(*to, &chunk{text: bytes.Clone(cur.text), ends: slices.Clone(cur.ends), ids: slices.Clone(cur.ids),
			hashes: slices.Clone(cur.hashes), meta: slices.Clone(cur.meta)})
		cur.text, cur.ends, cur.ids, cur.hashes, cur.meta = cur.text[:0], cur.ends[:0], cur.ids[:0], cur.hashes[:0], cur.meta[:0]
	}

	for {
		rows, err := x.src.SearchRowsAfter(ctx, after, scanBatch)
		if err != nil {
			return fmt.Errorf("scan after id %d: %w", after, err)
		}

		if total += len(rows); total > x.maxRows {
			return errTooLarge
		}

		for _, r := range rows {
			if cur.add(r); len(cur.ids) == chunkRows {
				flush(&base, cur)
			}

			if curL.addLook(r); len(curL.ids) == chunkRows {
				flush(&look, curL)
			}
		}

		if len(rows) < scanBatch {
			break
		}

		after = rows[len(rows)-1].ID
	}

	flush(&base, cur)
	flush(&look, curL)
	x.mu.Lock()
	x.base, x.look, x.dirty, x.delta = base, look, map[int64]struct{}{}, map[int64][]model.SearchRow{}
	x.mu.Unlock()

	x.xid, x.seq, x.built, x.lastSync = xid, seq, time.Now(), time.Now()

	// Áp các thay đổi xảy ra trong lúc đọc rồi mới mở cho dùng.
	if err := x.sync(ctx); err != nil {
		return err
	}

	x.ready.Store(true)
	x.log.Info("search index ready", "rows", total, "took", time.Since(start).Round(time.Millisecond).String())

	return nil
}

// sync áp các thay đổi sau con trỏ: mỗi hash đã đổi được đọc lại từ DB, nên áp lại nhiều lần vẫn đúng.
func (x *Index) sync(ctx context.Context) error {
	for len(x.dirty) <= x.maxDel {
		changes, err := x.src.ChangesSince(ctx, x.xid, x.seq, changeBatch)
		if err != nil {
			return err
		}

		if len(changes) > 0 {
			if err := x.apply(ctx, changes); err != nil {
				return err
			}
		}

		// Không đẩy con trỏ qua dòng Pending (xem store.ChangesSince).
		for _, c := range changes {
			if c.Pending {
				x.lastSync = time.Now()
				return nil
			}

			x.xid, x.seq = c.XID, c.Seq
		}

		x.lastSync = time.Now()

		if len(changes) < changeBatch {
			return nil
		}
	}

	return nil
}

func (x *Index) apply(ctx context.Context, changes []model.Change) error {
	hashes := make([]int64, len(changes))
	for i, c := range changes {
		hashes[i] = c.Hash
	}

	slices.Sort(hashes)
	hashes = slices.Compact(hashes)

	rows, err := x.src.SearchRowsByHash(ctx, hashes)
	if err != nil {
		return err
	}

	x.mu.Lock()
	defer x.mu.Unlock()

	for _, h := range hashes {
		x.dirty[h] = struct{}{}
		delete(x.delta, h)
	}

	for _, r := range rows {
		x.delta[r.Hash] = append(x.delta[r.Hash], r)
	}

	return nil
}
