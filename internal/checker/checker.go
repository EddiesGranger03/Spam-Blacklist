package checker

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/nyaruka/phonenumbers"
	"golang.org/x/sync/singleflight"

	"vsf/internal/cache"
	"vsf/internal/lookalike"
	"vsf/internal/metrics"
	"vsf/internal/model"
	"vsf/internal/normalize"
	"vsf/internal/urlrisk"
)

type EntryFinder interface {
	FindMatches(ctx context.Context, keys []normalize.Key) ([]model.Entry, error)
}

type Filter interface{ Test(h uint64) bool }

type Epocher interface{ Epoch() string }

// Pender (tùy chọn, *changefeed.Feed thỏa mãn): true khi feed biết có thay đổi đã commit mà nguồn đọc chưa thấy
// (replica trễ, F6). Khi đó kết quả "không khớp" có thể sai tạm thời nên không được cache theo epoch hiện tại.
type Pender interface{ Pending() bool }

// PrimaryFinder (tùy chọn, *store.Store thỏa mãn): tra cứu thẳng trên primary, dùng để xác nhận lại kết quả âm
// từ replica khi feed đang Pending.
type PrimaryFinder interface {
	FindMatchesPrimary(ctx context.Context, keys []normalize.Key) ([]model.Entry, error)
}

var ErrInvalidInput = normalize.ErrInvalid

type Match struct {
	EntryID      int64  `json:"entry_id"`
	MatchType    string `json:"match_type"`
	MatchedValue string `json:"matched_value"`
	Category     string `json:"category"`
	RiskScore    int    `json:"risk_score"`
	Status       string `json:"status,omitempty"` // BLACKLIST hoặc WHITELIST
}

type Result struct {
	Type        string `json:"type"`
	Input       string `json:"input"`
	Normalized  string `json:"normalized"`
	Blacklisted bool   `json:"blacklisted"`
	// Whitelisted: có entry WHITELIST khớp; khi đó Blacklisted luôn false và Match trỏ tới entry WHITELIST.
	Whitelisted bool   `json:"whitelisted"`
	Match       *Match `json:"match,omitempty"`
	// LookalikeOf (chỉ type url): domain được bảo vệ mà host của URL nhìn giống, vd "gmail.com" cho "gmаil.com"
	// (chữ "а" Cyrillic). Chỉ là TÍN HIỆU để frontend cảnh báo, không đổi Blacklisted/Whitelisted. Rỗng khi
	// LookalikeReason là "mixed_script" (label trộn script nhưng không giống domain bảo vệ nào).
	LookalikeOf string `json:"lookalike_of,omitempty"`
	// LookalikeReason: confusable | combo | subdomain | mixed_script (xem package lookalike). Rỗng = không có tín hiệu.
	LookalikeReason string `json:"lookalike_reason,omitempty"`
	// Risk (chỉ type url, khi URL_RISK_ENABLED): đánh giá sơ loại của một URL KHÔNG khớp entry nào mà chuỗi có dấu hiệu
	// đáng ngờ (package urlrisk). Chỉ là CẢNH BÁO: không đổi Blacklisted/Whitelisted. nil = không có dấu hiệu (không
	// có nghĩa là an toàn) hoặc tính năng đang tắt.
	Risk *Risk `json:"risk,omitempty"`
}

// Risk là cảnh báo sơ loại của một URL.
type Risk struct {
	Level   string   `json:"level"` // "dangerous" hoặc "suspicious"
	Score   float64  `json:"score"`
	Reasons []string `json:"reasons"`
}

// ReviewSink nhận URL chưa có trong DB để chuyển cho bộ phận AI (package urlreview). Offer chạy trên đường check nên
// KHÔNG ĐƯỢC chặn hay làm I/O: chỉ đẩy vào hàng đợi có giới hạn.
type ReviewSink interface {
	Offer(normalized string, a urlrisk.Assessment)
}

type Item struct {
	Type  string `json:"type"`
	Value string `json:"value"`
	// Region (tùy chọn, mã ISO 3166-1 alpha-2 như "VN", "US") dùng để hiểu số điện thoại viết dạng nội địa.
	// Rỗng = dùng DEFAULT_REGION của server. Số có dấu "+" không phụ thuộc trường này.
	Region string `json:"region,omitempty"`
}

type BatchResult struct {
	Result
	Error string `json:"error,omitempty"`
}

const MaxBatch = 100

type Checker struct {
	region string
	filter Filter
	cache  cache.Cache
	sealer CacheSealer
	finder EntryFinder
	epoch  Epocher
	sf     singleflight.Group
	look   *lookalike.Detector
	risk   *urlrisk.Analyzer
	review ReviewSink

	batchSlots chan struct{} // semaphore toàn cục của CheckBatch (U6); nil = không giới hạn
}

// New tạo Checker với vùng mặc định, bộ lọc Bloom, cache, nguồn tra cứu DB và epoch.
func New(region string, f Filter, c cache.Cache, finder EntryFinder, e Epocher) *Checker {
	return &Checker{region: region, filter: f, cache: c, finder: finder, epoch: e}
}

// CacheSealer mã hóa giá trị cache để Redis không bao giờ giữ giá trị khớp dưới dạng rõ.
// *seal.Sealer thỏa mãn interface này.
type CacheSealer interface {
	Seal(plaintext, aad string) ([]byte, error)
	Open(blob []byte, aad string) (string, error)
}

const cacheAAD = "check-cache"

// SetCacheSealer bật việc mã hóa những gì checker ghi vào cache, và dùng chỉ mục blind có khóa
// (không dùng số điện thoại/URL gốc) trong khóa cache.
func (c *Checker) SetCacheSealer(cs CacheSealer) { c.sealer = cs }

type cached struct {
	Match *Match `json:"m"`
	// Exp: lúc entry khớp hết hạn. Cache hit sau thời điểm này bị bỏ qua để không trả kết quả "bị chặn" cho
	// một entry đã hết hạn (M7). Khóa cache chỉ đổi theo epoch (khi có thay đổi dữ liệu), còn hết hạn theo
	// thời gian thì không tạo thay đổi nào nên trước đây sai lệch kéo dài tới CACHE_TTL.
	Exp *time.Time `json:"x,omitempty"`
}

// SetLookalike bật tín hiệu domain nhìn giống (LookalikeOf/LookalikeReason) cho các check type url.
// nil = tắt. Gọi trước khi phục vụ request (trường không được bảo vệ bởi khóa).
func (c *Checker) SetLookalike(d *lookalike.Detector) { c.look = d }

// SetRisk bật sơ loại URL: cảnh báo Result.Risk và (nếu review khác nil) đưa URL cho bộ phận AI. a = nil = tắt.
// Gọi trước khi phục vụ request.
func (c *Checker) SetRisk(a *urlrisk.Analyzer, review ReviewSink) { c.risk, c.review = a, review }

// screen sơ loại một URL không khớp entry nào. Chỉ tính trên chuỗi (vài trăm ns đến vài µs), không I/O.
func (c *Checker) screen(res *Result) {
	if c.risk == nil || res.Type != string(normalize.TypeURL) {
		return
	}

	host, port, path, query := urlrisk.SplitNormalized(res.Normalized)
	a := c.risk.Assess(urlrisk.Input{Host: host, Port: port, Path: path, Query: query,
		Userinfo: urlrisk.HasUserinfo(res.Input), HasLook: c.look != nil,
		Look: lookalike.Finding{Of: res.LookalikeOf, Reason: lookalike.Reason(res.LookalikeReason)}})

	if a.Level != urlrisk.None {
		res.Risk = &Risk{Level: a.Level.String(), Score: a.Score, Reasons: a.Reasons()}

		if a.Level == urlrisk.Dangerous {
			metrics.URLRiskDangerous.Inc()
		} else {
			metrics.URLRiskSuspicious.Inc()
		}
	}

	if c.review != nil {
		c.review.Offer(res.Normalized, a)
	}
}

// ValidRegion: kiểm tra mã vùng có được thư viện số điện thoại hỗ trợ hay không (phân biệt hoa thường: "VN").
func ValidRegion(region string) bool {
	_, ok := supportedRegions[region]
	return ok
}

var supportedRegions = func() map[string]struct{} {
	m := map[string]struct{}{}
	for r := range phonenumbers.GetSupportedRegions() {
		m[r] = struct{}{}
	}

	return m
}()

// Check kiểm tra một giá trị có trong blacklist hay không: chuẩn hóa, lọc Bloom, cache, rồi tra DB nếu cần.
func (c *Checker) Check(ctx context.Context, typ normalize.Type, raw string) (Result, error) {
	return c.CheckRegion(ctx, typ, raw, "")
}

// CheckRegion giống Check nhưng cho phép client chỉ định vùng để hiểu số nội địa (M10). region rỗng = mặc định.
// Khóa cache dựa trên giá trị đã chuẩn hóa (E.164) nên không bị lẫn giữa các vùng.
func (c *Checker) CheckRegion(ctx context.Context, typ normalize.Type, raw, region string) (Result, error) {
	res := Result{Type: string(typ), Input: raw}

	if region == "" {
		region = c.region
	} else if region = strings.ToUpper(region); !ValidRegion(region) {
		metrics.CheckResult.WithLabelValues("invalid").Inc()
		return res, fmt.Errorf("%w: unknown region %q", ErrInvalidInput, region)
	}

	normalized, keys, err := normalize.Candidates(typ, raw, region)
	if err != nil {
		metrics.CheckResult.WithLabelValues("invalid").Inc()
		return res, err
	}

	res.Normalized = normalized

	if typ == normalize.TypeURL && c.look != nil {
		// Tính lại mỗi lần (vài trăm ns, xem package lookalike) thay vì cache: tín hiệu không phụ thuộc dữ liệu
		// blacklist nên không cần đi qua cache/epoch, và đường Bloom-âm (phổ biến nhất) cũng có tín hiệu.
		f := c.look.CheckHost(hostOf(normalized))
		res.LookalikeOf, res.LookalikeReason = f.Of, string(f.Reason)
	}

	maybe := make([]normalize.Key, 0, len(keys))

	for _, k := range keys {
		if c.filter.Test(uint64(k.Hash)) {  // #nosec G115 -- chủ ý: cùng bit pattern với hash đã lưu trong BIGINT
			maybe = append(maybe, k)
		}
	}

	if len(maybe) == 0 {
		metrics.CheckLayer.WithLabelValues("bloom").Inc()
		metrics.CheckResult.WithLabelValues("safe").Inc()
		countLookalike(res)
		c.screen(&res)

		return res, nil
	}

	cacheID := normalized
	if len(keys[0].Blind) > 0 { // keys[0] is the exact candidate; its blind index hides the raw value
		cacheID = hex.EncodeToString(keys[0].Blind)
	}

	cacheKey := fmt.Sprintf("chk:%s:%s:%s", c.epoch.Epoch(), typ, cacheID)

	if b, ok := c.cache.Get(ctx, cacheKey); ok {
		var cv cached
		if c.openCache(b, &cv) == nil && (cv.Exp == nil || cv.Exp.After(time.Now())) {
			metrics.CheckLayer.WithLabelValues("cache").Inc()
			return c.finish(res, cv.Match), nil
		}
	}

	v, err, _ := c.sf.Do(cacheKey, func() (any, error) {
		dbctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		// Truy vấn TẤT CẢ ứng viên chứ không chỉ các ứng viên Bloom báo "có thể": entry WHITELIST không nằm trong filter,
		// nhưng phải thắng luật BLACKLIST domain/prefix mà Bloom đã báo. FindMatches tự kiểm tra khớp chính xác từng khóa.
		pending := c.pending() // đọc TRƯỚC truy vấn: message tới trong lúc truy vấn cũng được bắt bởi lần đọc sau

		entries, err := c.finder.FindMatches(dbctx, keys)
		if err != nil {
			return nil, err
		}

		m, exp := bestWithExpiry(dropBroadenedWhitelist(entries, keys))

		if m == nil && (pending || c.pending()) {
			// F6: replica có thể chưa có dòng vừa ghi ở pod khác. Hỏi primary (nếu có) để trả lời đúng ngay,
			// và KHÔNG cache kết quả âm theo epoch cũ (epoch sẽ đổi khi catch-up đọc được thay đổi).
			if pf, ok := c.finder.(PrimaryFinder); ok {
				if pe, perr := pf.FindMatchesPrimary(dbctx, keys); perr == nil {
					m, exp = bestWithExpiry(dropBroadenedWhitelist(pe, keys))
				}
			}

			if m == nil {
				metrics.CheckNegativeNotCached.Inc()
				return m, nil
			}
		}

		if b, err := c.sealCache(cached{Match: m, Exp: exp}); err == nil {
			c.cache.Set(dbctx, cacheKey, b)
		}

		return m, nil
	})
	if err != nil {
		metrics.CheckResult.WithLabelValues("error").Inc()
		return res, fmt.Errorf("lookup: %w", err)
	}

	m, _ := v.(*Match)
	metrics.CheckLayer.WithLabelValues("db").Inc()

	if m == nil {
		metrics.BloomFalsePositive.Inc()
	}

	return c.finish(res, m), nil
}

// pending: feed đang biết có thay đổi chưa áp (xem Pender). Epocher không cài Pender thì luôn false.
func (c *Checker) pending() bool {
	p, ok := c.epoch.(Pender)
	return ok && p.Pending()
}

// finish điền kết quả (blacklisted hoặc safe) và tăng metric tương ứng.
//
// URL khớp WHITELIST thì bỏ tín hiệu lookalike: admin đã xác nhận domain đó là thật (vd domain IDN hợp lệ
// của chính doanh nghiệp), cảnh báo "nhìn giống" khi đó chỉ gây nhiễu cho người dùng.
func (c *Checker) finish(res Result, m *Match) Result {
	if m != nil && m.Status == model.StatusWhitelist {
		res.Whitelisted, res.Match = true, m
		res.LookalikeOf, res.LookalikeReason = "", ""
		metrics.CheckResult.WithLabelValues("whitelisted").Inc()
	} else if m != nil {
		res.Blacklisted, res.Match = true, m
		metrics.CheckResult.WithLabelValues("blacklisted").Inc()
	} else {
		metrics.CheckResult.WithLabelValues("safe").Inc()
		c.screen(&res)
	}

	countLookalike(res)

	return res
}

// countLookalike tăng vsf_check_lookalike_total{reason} khi kết quả cuối có tín hiệu lookalike.
func countLookalike(res Result) {
	if res.LookalikeReason != "" {
		metrics.CheckLookalike.WithLabelValues(res.LookalikeReason).Inc()
	}
}

// hostOf lấy hostname từ giá trị URL đã chuẩn hóa ("host[:port]/path?query", xem normalize.URLParts.Full).
// IPv6 ("[...]") trả về rỗng: không có khái niệm lookalike cho IP.
func hostOf(normalized string) string {
	if strings.HasPrefix(normalized, "[") {
		return ""
	}

	if i := strings.IndexAny(normalized, ":/?"); i >= 0 {
		return normalized[:i]
	}

	return normalized
}

// dropBroadenedWhitelist bỏ các entry WHITELIST chỉ khớp qua khóa mở rộng (normalize.Key.Broadened: host bỏ port, path
// giải mã %2f, exact bỏ query). Khóa mở rộng tồn tại để BLACKLIST không bị lách; cho WHITELIST thắng qua chúng là âm tính
// giả (whitelist exact "site.com/redirect" sẽ cho qua "site.com/redirect?to=evil.com"). WHITELIST khớp khóa gốc vẫn thắng
// mọi BLACKLIST như trước. Không cấp phát khi không có entry nào bị bỏ. O(entries x keys), cả hai đều nhỏ (<= ~90 khóa).
func dropBroadenedWhitelist(entries []model.Entry, keys []normalize.Key) []model.Entry {
	for i := range entries {
		if entries[i].Status == model.StatusWhitelist && !normalize.WhitelistEligible(keys, entries[i].MatchType, entries[i].Value) {
			out := append([]model.Entry(nil), entries[:i]...)

			for _, e := range entries[i+1:] {
				if e.Status != model.StatusWhitelist || normalize.WhitelistEligible(keys, e.MatchType, e.Value) {
					out = append(out, e)
				}
			}

			return out
		}
	}

	return entries
}

// best chọn entry thắng (xem bestWithExpiry) và chuyển thành Match.
func best(entries []model.Entry) *Match {
	m, _ := bestWithExpiry(entries)
	return m
}

// bestWithExpiry như best, nhưng trả thêm thời điểm hết hạn của entry được chọn.
//
// Ưu tiên: WHITELIST thắng mọi BLACKLIST (kể cả luật domain/prefix rộng hơn); trong cùng nhóm status thì
// risk cao nhất, hòa thì id nhỏ nhất.
func bestWithExpiry(entries []model.Entry) (*Match, *time.Time) {
	var top *model.Entry

	for i := range entries {
		e := &entries[i]
		if top != nil && (top.Status == model.StatusWhitelist) != (e.Status == model.StatusWhitelist) {
			if e.Status == model.StatusWhitelist {
				top = e
			}

			continue
		}

		if top == nil || e.RiskScore > top.RiskScore || (e.RiskScore == top.RiskScore && e.ID < top.ID) {
			top = e
		}
	}

	if top == nil {
		return nil, nil
	}

	return &Match{EntryID: top.ID, MatchType: top.MatchType, MatchedValue: top.Value,
		Category: top.Category, RiskScore: top.RiskScore, Status: top.Status}, top.ExpiresAt
}

// CheckBatch kiểm tra nhiều mục song song (tối đa batchPerRequest goroutine mỗi request, và tối đa
// SetBatchConcurrency goroutine cho MỌI request batch cùng lúc) và giữ nguyên thứ tự kết quả (mỗi goroutine ghi đúng
// ô out[i] của nó).
//
// U6 (docs/SCALE_TEST.md 6.6): trước đây chỉ có trần 16 mỗi request, nên N request batch đồng thời mở 16·N goroutine
// tranh CPU/DB và chỉ làm p99 tăng (35 -> 140 ms khi c=8 -> 32) mà không thêm thông lượng. Semaphore toàn cục giữ
// số mục đang chạy ở mức CPU phục vụ được; phần dư xếp hàng. Request bị hủy khi đang chờ thì các mục chưa chạy trả
// "request canceled" thay vì chờ tiếp.
func (c *Checker) CheckBatch(ctx context.Context, items []Item) []BatchResult {
	out := make([]BatchResult, len(items))
	sem := make(chan struct{}, batchPerRequest)
	var wg sync.WaitGroup

	for i, it := range items {
		sem <- struct{}{}

		if !c.acquireBatchSlot(ctx) {
			<-sem
			out[i] = BatchResult{Result: Result{Type: it.Type, Input: it.Value}, Error: "request canceled"}

			continue
		}

		wg.Add(1)

		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer c.releaseBatchSlot()
			out[i] = c.checkItem(ctx, it)
		}()
	}

	wg.Wait()
	return out
}

// batchPerRequest là số mục tối đa một request batch chạy song song (trần cũ, giữ nguyên).
const batchPerRequest = 16

// SetBatchConcurrency đặt trần TOÀN CỤC số mục batch chạy đồng thời (mọi request cộng lại). n <= 0 = không giới hạn
// toàn cục (chỉ còn trần batchPerRequest mỗi request). Gọi trước khi phục vụ request.
func (c *Checker) SetBatchConcurrency(n int) {
	if n <= 0 {
		c.batchSlots = nil
		return
	}

	c.batchSlots = make(chan struct{}, n)
}

// acquireBatchSlot lấy một chỗ trong semaphore toàn cục; false nếu ctx bị hủy trong lúc chờ.
func (c *Checker) acquireBatchSlot(ctx context.Context) bool {
	if c.batchSlots == nil {
		return true
	}

	select {
	case c.batchSlots <- struct{}{}:
		metrics.CheckBatchInFlight.Inc()
		return true
	default:
	}

	metrics.CheckBatchQueued.Inc()

	select {
	case c.batchSlots <- struct{}{}:
		metrics.CheckBatchInFlight.Inc()
		return true
	case <-ctx.Done():
		return false
	}
}

// releaseBatchSlot trả chỗ đã lấy bằng acquireBatchSlot.
func (c *Checker) releaseBatchSlot() {
	if c.batchSlots != nil {
		metrics.CheckBatchInFlight.Dec()
		<-c.batchSlots
	}
}

// checkItem xử lý đúng một mục của batch và không bao giờ để panic thoát ra ngoài.
//
// Vì sao cần: CheckBatch chạy mỗi mục trong goroutine riêng, mà chimw.Recoverer chỉ bắt panic ở
// goroutine của request. Trong Go, một panic không ai bắt ở BẤT KỲ goroutine nào sẽ kết thúc cả
// process, nên một đầu vào lạ làm một thư viện (phonenumbers, idna, publicsuffix...) panic sẽ đủ để
// một request vô danh sập cả server. Các mục của batch độc lập nhau (mỗi mục chỉ ghi vào ô kết quả
// của nó), nên cô lập lỗi theo từng mục là an toàn: mục lỗi trả "internal error", các mục còn lại
// vẫn có kết quả đúng.
//
// Cố ý KHÔNG dùng chung một helper "an toàn" cho mọi goroutine của dự án: mỗi nơi cần chính sách
// khác nhau (job import phải đánh dấu failed, vòng lặp nền nên khởi động lại hoặc để sập), xem
// docs/BAO_CAO_TONG_HOP.md.
func (c *Checker) checkItem(ctx context.Context, it Item) (out BatchResult) {
	defer func() {
		if r := recover(); r != nil {
			metrics.CheckPanics.Inc()
			// Không log it.Value: đó là số điện thoại/URL của khách. Type và stack là đủ để điều tra.
			slog.Error("panic khi kiểm tra một mục của batch; mục này trả internal error",
				"panic", fmt.Sprint(r), "type", it.Type, "stack", string(debug.Stack()))

			out = BatchResult{Result: Result{Type: it.Type, Input: it.Value}, Error: "internal error"}
		}
	}()

	res, err := c.CheckRegion(ctx, normalize.Type(it.Type), it.Value, it.Region)
	out = BatchResult{Result: res}

	if err != nil {
		if errors.Is(err, ErrInvalidInput) {
			out.Error = err.Error()
		} else {
			out.Error = "internal error"
		}
	}

	return out
}

// sealCache mã hóa giá trị cache bằng sealer (nếu có) trước khi ghi vào Redis.
func (c *Checker) sealCache(v cached) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil || c.sealer == nil {
		return b, err
	}

	return c.sealer.Seal(string(b), cacheAAD)
}

// openCache giải mã và parse giá trị cache đọc từ Redis.
func (c *Checker) openCache(b []byte, v *cached) error {
	if c.sealer != nil {
		plain, err := c.sealer.Open(b, cacheAAD)
		if err != nil {
			return err
		}

		b = []byte(plain)
	}

	return json.Unmarshal(b, v)
}
