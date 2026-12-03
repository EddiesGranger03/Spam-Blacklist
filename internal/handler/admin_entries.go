package handler

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"vsf/internal/checker"
	"vsf/internal/model"
	"vsf/internal/normalize"
	"vsf/internal/search"
	"vsf/internal/store"
)

// actorOf tạo model.Actor từ ID, email và IP của admin (dùng để ghi audit).
func actorOf(id int64, email, ip string) model.Actor {
	return model.Actor{ID: id, Email: email, IP: ip}
}

type entriesData struct {
	Entries   []model.Entry
	Pager     pager
	Size      int
	Type      string
	Category  string
	Status    string
	Estimate  int64
	BloomN    uint64
	Ready     bool
	Asc       bool
	ToggleURL string

	// Chỉ có khi đang tìm (Searched): không dùng link GET vì giá trị tìm không được nằm trong URL.
	Searched bool
	Query    string
	Lookup   lookup
	Partial  bool           // kết quả gồm cả dòng chỉ chứa giá trị tìm (Handler.Search)
	Similar  map[int64]bool // id trên trang này chỉ khớp vì nhìn giống (đổi font, thay số)
}

type entryForm struct {
	ID        int64
	Type      string
	MatchType string
	Value     string
	Status    string
	Category  string
	RiskScore string // giữ nguyên chữ admin gõ: để trống thì hiện lại trống, không thành 0
	Source    string
	Note      string
	ExpiresAt string
	Error     string
	Notice    string // gợi ý (không phải lỗi), ví dụ match_type đề xuất cho URL có path
}

// suggestURLMatchType đề xuất match_type cho một entry URL mà admin để "mặc định" (domain). Mặc định chỉ đúng khi giá trị
// là một host; giá trị có path mà để domain thì NormalizeEntry từ chối, còn lặng lẽ cắt path đi sẽ chặn cả domain sạch
// (goodsite.com/uploads/evil.exe -> chặn toàn bộ goodsite.com). Vì vậy:
//   - có query -> exact (prefix không nhận query);
//   - có path  -> prefix (chặn path đó và mọi path con, không chặn phần còn lại của domain);
//   - có port  -> prefix (domain không nhận port; prefix không path = mọi path trên host:port đó).
//
// Trả về "" khi mặc định domain đã đúng hoặc giá trị không phải URL hợp lệ (để NormalizeEntry báo lỗi như cũ).
func suggestURLMatchType(value string) (normalize.MatchType, string) {
	p, err := normalize.ParseURL(value)
	if err != nil {
		return "", ""
	}

	switch {
	case p.Query != "":
		return normalize.MatchExact, "Giá trị có query nên đã chọn exact (chỉ khớp đúng URL này, sau khi bỏ tham số theo dõi và sắp xếp query). " +
			"Muốn chặn cả path này với mọi query: bỏ phần ?... và chọn exact (không query) hoặc prefix. Kiểm tra rồi bấm Lưu."
	case p.Path != "":
		return normalize.MatchPrefix, "Giá trị có path nên đã chọn prefix: chặn " + p.Host() + p.Path + " và mọi path con, " +
			"KHÔNG chặn phần còn lại của " + p.Hostname + ". Chọn exact nếu chỉ muốn chặn đúng URL này, domain nếu muốn chặn cả tên miền " +
			"(khi đó bỏ path). Kiểm tra rồi bấm Lưu."
	case p.Port != "":
		return normalize.MatchPrefix, "Giá trị có port nên đã chọn prefix (mọi path trên " + p.Host() + "). Kiểm tra rồi bấm Lưu."
	}

	return "", ""
}

// listEntries hiển thị danh sách entry theo bộ lọc và trang.
func (h *Handler) listEntries(w http.ResponseWriter, r *http.Request) {
	h.showEntries(w, r, r.URL.Query(), "")
}

// searchEntries tìm entry theo số điện thoại hoặc URL, kèm bộ lọc của danh sách. Dùng POST để giá trị tìm không vào URL,
// lịch sử trình duyệt hay access log. Không có giá trị tìm thì trả danh sách thường.
func (h *Handler) searchEntries(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	h.showEntries(w, r, r.PostForm, strings.TrimSpace(r.PostFormValue("q")))
}

// searchLimit lớn hơn số khóa tối đa của một URL (normalize.Candidates), nên mọi kết quả tìm nằm gọn trong một trang.
const searchLimit = 200

// lookup là kết quả hiểu giá trị admin gõ vào (ô tìm và trang Check thử).
type lookup struct {
	Type    normalize.Type // loại đã chọn hoặc tự nhận diện; rỗng nếu không nhận ra
	Err     string         // thông báo cho admin; rỗng nếu giá trị hợp lệ
	Suggest []string       // tên miền có thật trong danh sách, gợi ý cho tên trần ("vinfast")
	keys    []normalize.Key
}

// TypeLabel là tên loại để hiển thị.
func (l lookup) TypeLabel() string {
	if l.Type == normalize.TypePhone {
		return "Số điện thoại"
	}

	return "URL"
}

// resolveLookup xác định loại (typ là phone/url thì dùng luôn, còn lại thì tự nhận diện) và các khóa tra cứu của raw. Giá trị
// sai trả về trong lookup.Err; error chỉ dành cho lỗi hệ thống. Tên miền đoán được chỉ tra thẳng DB, không qua Checker, vì
// Checker có thể đưa URL vào hàng đợi AI.
func (h *Handler) resolveLookup(ctx context.Context, typ, raw string) (lookup, error) {
	l := lookup{Type: normalize.Type(typ)}

	if l.Type != normalize.TypePhone && l.Type != normalize.TypeURL {
		t, err := normalize.DetectType(raw)
		if err != nil {
			l.Type = ""
			l.Err = "Không nhận ra số điện thoại hay URL (giá trị trống hoặc là email). Nhập ví dụ 0901 234 567 hoặc evil.com/x."

			return l, nil
		}

		l.Type = t
	}

	_, keys, err := normalize.Candidates(l.Type, raw, h.Cfg.DefaultRegion)
	if err == nil {
		l.keys = keys
		return l, nil
	}

	if l.Type == normalize.TypePhone {
		l.Err = "Số điện thoại không hợp lệ. Nhập ví dụ 0901 234 567 hoặc +84901234567."
		return l, nil
	}

	guesses := normalize.GuessDomains(raw)
	if len(guesses) == 0 {
		l.Err = "URL không hợp lệ. Nhập ví dụ evil.com hoặc http://evil.com/x."
		return l, nil
	}

	l.Err = "Đây là tên trần, chưa phải tên miền đầy đủ. Giá trị lưu được mã hóa nên chỉ tìm được tên miền đầy đủ, ví dụ evil.com."

	guessKeys := make([]normalize.Key, len(guesses))
	for i, g := range guesses {
		guessKeys[i] = normalize.MakeKey(normalize.TypeURL, normalize.MatchDomain, g)
	}

	found, err := h.Store.FindMatches(ctx, guessKeys)
	if err != nil {
		return l, err
	}

	// Duyệt theo guesses để giữ thứ tự ưu tiên của đuôi tên miền.
	for _, g := range guesses {
		if slices.ContainsFunc(found, func(e model.Entry) bool { return e.Value == g }) {
			l.Suggest = append(l.Suggest, g)
		}
	}

	return l, nil
}

// pageSizes là các cỡ trang cho phép; phần tử đầu là mặc định. Không vượt trần Limit của store.ListEntries (200).
var pageSizes = []int{50, 100, 200}

// pager là thanh phân trang. Khi đang tìm, các URL để trống: nút gửi lại form tìm (POST) kèm số trang.
type pager struct {
	Page, Pages, Total, From, To        int64
	FirstURL, PrevURL, NextURL, LastURL string
	Links                               []pageLink
}

type pageLink struct {
	Page int64 // 0 = dấu "…"
	URL  string
}

func (p pager) Prev() int64 { return p.Page - 1 }
func (p pager) Next() int64 { return p.Page + 1 }

// newPager kẹp page vào [1, số trang] và dựng danh sách số trang: đầu, cuối và hai trang mỗi bên của trang hiện tại.
func newPager(page, total int64, size int) pager {
	n := int64(size)
	p := pager{Total: total, Pages: max(1, (total+n-1)/n)}
	p.Page = min(max(1, page), p.Pages)
	p.From, p.To = min(total, (p.Page-1)*n+1), min(total, p.Page*n)

	last := int64(0)

	for _, i := range []int64{1, p.Page - 2, p.Page - 1, p.Page, p.Page + 1, p.Page + 2, p.Pages} {
		if i <= last || i > p.Pages {
			continue
		}

		if i > last+1 {
			p.Links = append(p.Links, pageLink{})
		}

		p.Links = append(p.Links, pageLink{Page: i})
		last = i
	}

	return p
}

// entryCounts nhớ tổng số dòng theo bộ lọc trong countTTL, chỉ khi đếm chậm: đếm cả bảng vài triệu dòng mất hàng trăm ms.
type entryCounts struct {
	mu sync.Mutex
	m  map[string]entryCount
}

type entryCount struct {
	n  int64
	at time.Time
}

const (
	countTTL  = 15 * time.Second
	slowCount = 50 * time.Millisecond
)

func (h *Handler) countEntries(ctx context.Context, f store.ListFilter) (int64, error) {
	key := f.Type + "|" + f.Status + "|" + f.Category

	h.counts.mu.Lock()
	c, ok := h.counts.m[key]
	h.counts.mu.Unlock()

	if ok && time.Since(c.at) < countTTL {
		return c.n, nil
	}

	start := time.Now()

	n, err := h.Store.CountEntries(ctx, f)
	if err != nil || time.Since(start) < slowCount {
		return n, err
	}

	h.counts.mu.Lock()
	defer h.counts.mu.Unlock()

	if h.counts.m == nil {
		h.counts.m = map[string]entryCount{}
	}

	h.counts.m[key] = entryCount{n: n, at: time.Now()} // số khóa bị chặn bởi số bộ lọc hợp lệ

	return n, nil
}

// listPage đọc một trang của danh sách. Trang kề (after/before) dùng keyset; nhảy tới số trang dùng OFFSET từ đầu gần hơn.
func (h *Handler) listPage(ctx context.Context, d *entriesData, f store.ListFilter, page int64, q url.Values) error {
	total, err := h.countEntries(ctx, f)
	if err != nil {
		return err
	}

	d.Pager = newPager(page, total, d.Size)
	p := d.Pager

	if p.Page > 1 && p.Page == page {
		kf := f
		if kf.Cursor, _ = strconv.ParseInt(q.Get("after"), 10, 64); kf.Cursor <= 0 {
			kf.Cursor, _ = strconv.ParseInt(q.Get("before"), 10, 64)
			kf.Back = true
		}

		if kf.Cursor > 0 {
			// Rỗng nghĩa là các dòng sau/trước cursor vừa bị xóa: đọc theo số trang.
			if d.Entries, _, err = h.Store.ListEntries(ctx, kf); err != nil || len(d.Entries) > 0 {
				d.Pager.To = p.From + int64(len(d.Entries)) - 1
				return err
			}
		}
	}

	f.Offset = (p.Page - 1) * int64(d.Size)
	if tail := total - p.To; tail < f.Offset {
		f.Back, f.Offset, f.Limit = true, tail, int(p.To-p.From+1)
	}

	d.Entries, _, err = h.Store.ListEntries(ctx, f)

	return err
}

// searchPage tìm raw và đọc một trang kết quả: trước hết là các entry khớp chính xác hoặc bao trùm giá trị (tra DB), sau đó là
// các entry chứa giá trị, cuối cùng là các domain chỉ nhìn giống (index trong RAM). Index chưa sẵn sàng thì chỉ có phần đầu.
func (h *Handler) searchPage(ctx context.Context, d *entriesData, f store.ListFilter, raw string, page int64) error {
	l, err := h.resolveLookup(ctx, d.Type, raw)
	if err != nil {
		return err
	}

	d.Searched, d.Query = true, raw
	needleURL, needlePhone := normalize.PartialNeedles(raw, h.Cfg.DefaultRegion)
	d.Partial = h.Search.Ready() && l.Type != "" && (needleURL != "" || needlePhone != "")

	if d.Partial {
		l.Err, l.Suggest = "", nil
	}

	d.Lookup = l
	if l.Err != "" {
		return nil
	}

	if len(l.keys) > 0 {
		f.Search, f.Limit = l.keys, searchLimit
		if d.Entries, _, err = h.Store.ListEntries(ctx, f); err != nil {
			return err
		}
	}

	if !d.Partial {
		d.Pager = newPager(1, int64(len(d.Entries)), searchLimit)
		return nil
	}

	ids, similar, err := h.Search.Search(ctx, search.Query{URL: needleURL, Phone: needlePhone, Type: d.Type, Status: f.Status,
		Category: f.Category, Asc: f.Asc})
	if err != nil {
		return err
	}

	exact := make([]int64, len(d.Entries))
	for i, e := range d.Entries {
		exact[i] = e.ID
	}

	isExact := func(id int64) bool { return slices.Contains(exact, id) }
	ids = append(exact, slices.DeleteFunc(ids, isExact)...)
	literal := int64(len(ids))
	ids = append(ids, slices.DeleteFunc(similar, isExact)...)
	d.Pager = newPager(page, int64(len(ids)), d.Size)

	if len(ids) == 0 {
		return nil
	}

	d.Similar = map[int64]bool{}
	for i := max(literal, d.Pager.From-1); i < d.Pager.To; i++ {
		d.Similar[ids[i]] = true
	}

	d.Entries, err = h.Store.EntriesByID(ctx, ids[d.Pager.From-1:d.Pager.To])

	return err
}

// showEntries dựng bảng entry từ bộ lọc q; raw khác rỗng thì chỉ lấy các entry khớp giá trị đó.
func (h *Handler) showEntries(w http.ResponseWriter, r *http.Request, q url.Values, raw string) {
	d := entriesData{
		Type:     q.Get("type"),
		Category: q.Get("category"),
		Status:   q.Get("status"),
		Asc:      q.Get("dir") == "asc",
	}
	if d.Type != "phone" && d.Type != "url" {
		d.Type = ""
	}

	if d.Status != model.StatusBlacklist && d.Status != model.StatusWhitelist {
		d.Status = ""
	}

	if d.Category != model.CategoryNone && !slices.Contains(model.Categories, d.Category) {
		d.Category = ""
	}

	// Cặp status/category không thể cùng xảy ra thì bỏ category, để không ra danh sách rỗng khó hiểu (entries.js làm tương tự).
	if (d.Status == model.StatusWhitelist && d.Category != model.CategoryNone) ||
		(d.Status == model.StatusBlacklist && d.Category == model.CategoryNone) {
		d.Category = ""
	}

	d.Size, _ = strconv.Atoi(q.Get("size"))
	if !slices.Contains(pageSizes, d.Size) {
		d.Size = pageSizes[0]
	}

	// link tới một trang; cursor (tùy chọn) là cặp "after"/"before" và id, để không phải dùng OFFSET.
	link := func(dir string, page int64, cursor string, id int64) string {
		v := url.Values{"dir": {dir}}

		if d.Type != "" {
			v.Set("type", d.Type)
		}

		if d.Category != "" {
			v.Set("category", d.Category)
		}

		if d.Status != "" {
			v.Set("status", d.Status)
		}

		if d.Size != pageSizes[0] {
			v.Set("size", strconv.Itoa(d.Size))
		}

		if page > 1 {
			v.Set("page", strconv.FormatInt(page, 10))
		}

		if cursor != "" && page > 1 {
			v.Set(cursor, strconv.FormatInt(id, 10))
		}

		return "/admin/entries?" + v.Encode()
	}

	thisDir, otherDir := "desc", "asc"

	if d.Asc {
		thisDir, otherDir = "asc", "desc"
	}

	d.ToggleURL = link(otherDir, 1, "", 0)

	f := store.ListFilter{
		Type:     d.Type,
		Category: d.Category,
		Status:   d.Status,
		Limit:    d.Size,
		Asc:      d.Asc,
	}

	// "none" nghĩa là WHITELIST. Lọc theo status để không bỏ sót dòng WHITELIST cũ còn mang category thật.
	if f.Category == model.CategoryNone {
		f.Category, f.Status = "", model.StatusWhitelist
	}

	page, _ := strconv.ParseInt(q.Get("page"), 10, 64)

	var err error
	if raw != "" {
		err = h.searchPage(r.Context(), &d, f, raw, page)
	} else {
		err = h.listPage(r.Context(), &d, f, page, q)
	}

	if err != nil {
		h.serverError(w, r, err)
		return
	}

	if !d.Searched {
		p := &d.Pager
		for i := range p.Links {
			p.Links[i].URL = link(thisDir, p.Links[i].Page, "", 0)
		}

		p.FirstURL, p.LastURL = link(thisDir, 1, "", 0), link(thisDir, p.Pages, "", 0)

		if n := len(d.Entries); n > 0 {
			p.PrevURL = link(thisDir, p.Page-1, "before", d.Entries[0].ID)
			p.NextURL = link(thisDir, p.Page+1, "after", d.Entries[n-1].ID)
		}
	}

	d.Estimate, _ = h.Store.EstimatedCount(r.Context())
	d.BloomN, d.Ready = h.Bloom.Items(), h.Bloom.Ready()
	pd := h.newPage(r, "Blacklist", "entries", d)

	if isHTMX(r) {
		h.render(w, http.StatusOK, "entries", "entries_table", pd)
		return
	}

	h.render(w, http.StatusOK, "entries", "layout", pd)
}

// renderForm hiển thị lại form entry kèm lỗi (dùng khi nhập sai).
func (h *Handler) renderForm(w http.ResponseWriter, r *http.Request, f entryForm) {
	h.renderFormStatus(w, r, http.StatusOK, f)
}

// renderFormStatus như renderForm nhưng với mã HTTP tùy chọn (409 khi giá trị trùng entry khác).
func (h *Handler) renderFormStatus(w http.ResponseWriter, r *http.Request, code int, f entryForm) {
	if !isHTMX(r) {
		http.Redirect(w, r, "/admin/entries", http.StatusSeeOther)
		return
	}

	pd := h.newPage(r, "Entry", "entries", f)
	h.render(w, code, "entries", "entry_form", pd)
}

// newEntryForm hiển thị form thêm entry mới.
func (h *Handler) newEntryForm(w http.ResponseWriter, r *http.Request) {
	h.renderForm(w, r, entryForm{Type: "phone", RiskScore: "50", Status: model.StatusBlacklist})
}

// parseEntryForm đọc và kiểm tra dữ liệu form thành entry nhập liệu.
func parseEntryForm(r *http.Request) (entryForm, model.EntryInput, error) {
	if err := r.ParseForm(); err != nil {
		return entryForm{}, model.EntryInput{}, errors.New("dữ liệu form không hợp lệ")
	}

	f := entryForm{
		Type: r.PostFormValue("type"), MatchType: r.PostFormValue("match_type"),
		Value: strings.TrimSpace(r.PostFormValue("value")), Category: r.PostFormValue("category"),
		Status:    strings.ToUpper(strings.TrimSpace(r.PostFormValue("status"))),
		RiskScore: strings.TrimSpace(r.PostFormValue("risk_score")), Source: strings.TrimSpace(r.PostFormValue("source")),
		Note: strings.TrimSpace(r.PostFormValue("note")), ExpiresAt: strings.TrimSpace(r.PostFormValue("expires_at")),
	}

	// WHITELIST: form khóa hai trường này nên trình duyệt không gửi; có gửi thì cũng bỏ qua.
	if f.Status == model.StatusWhitelist {
		f.Category, f.RiskScore = model.CategoryNone, "0"
	}

	// Validate đổi category rỗng thành spam; với BLACKLIST ghi rõ (form, hoặc chuyển từ WHITELIST) thì phải là lựa chọn thật.
	if f.Status == model.StatusBlacklist && (f.Category == "" || f.Category == model.CategoryNone) {
		f.Category = ""
		return f, model.EntryInput{}, errors.New("entry BLACKLIST phải có category: hãy chọn một category")
	}

	score, err := strconv.Atoi(f.RiskScore)
	if err != nil {
		return f, model.EntryInput{}, errors.New("risk_score phải là số 0–100")
	}

	exp, err := store.ParseExpiry(f.ExpiresAt)
	if err != nil {
		return f, model.EntryInput{}, errors.New("ngày hết hạn không hợp lệ (dùng YYYY-MM-DD)")
	}

	in := model.EntryInput{Status: f.Status, Category: f.Category, RiskScore: score, Source: f.Source, Note: f.Note, ExpiresAt: exp}
	if err := in.Validate(); err != nil {
		return f, in, err
	}

	return f, in, nil
}

// createEntry tạo một entry mới từ form, ghi audit rồi chuyển hướng.
func (h *Handler) createEntry(w http.ResponseWriter, r *http.Request) {
	f, in, err := parseEntryForm(r)
	if err != nil {
		f.Error = userMessage(err)
		h.renderForm(w, r, f)
		return
	}

	// URL để match_type mặc định nhưng có path/query/port: không lưu, mà hiện lại form với match_type đề xuất để admin xác
	// nhận (không đoán thay admin). Số điện thoại không đi qua nhánh này.
	if normalize.Type(f.Type) == normalize.TypeURL && f.MatchType == "" {
		if m, msg := suggestURLMatchType(f.Value); m != "" {
			f.MatchType, f.Notice = string(m), msg
			h.renderForm(w, r, f)

			return
		}
	}

	key, err := normalize.NormalizeEntry(normalize.Type(f.Type), normalize.MatchType(f.MatchType), f.Value, h.Cfg.DefaultRegion)
	if err != nil {
		f.Error = userMessage(err)
		h.renderForm(w, r, f)
		return
	}

	wctx, wcancel := writeCtx(r)
	defer wcancel()

	if _, err := h.Store.CreateEntry(wctx, key, in, h.actorFrom(r)); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			f.Error = "Giá trị này đã có trong danh sách."
			h.renderForm(w, r, f)
			return
		}

		if errors.Is(err, normalize.ErrInvalid) {
			f.Error = userMessage(err)
			h.renderForm(w, r, f)
			return
		}

		h.serverError(w, r, err)
		return
	}

	h.afterWrite(r)
	w.Header().Set("HX-Redirect", "/admin/entries?flash=created")
	w.WriteHeader(http.StatusNoContent)
}

// entryID lấy ID entry từ đường dẫn; trả false nếu không hợp lệ.
func entryID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}

// editEntryForm hiển thị form sửa một entry.
func (h *Handler) editEntryForm(w http.ResponseWriter, r *http.Request) {
	id, ok := entryID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}

	e, err := h.Store.GetEntry(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		h.serverError(w, r, err)
		return
	}

	f := entryForm{ID: e.ID, Type: e.Type, MatchType: e.MatchType, Value: e.Value, Status: e.Status, Category: e.Category,
		RiskScore: strconv.Itoa(e.RiskScore), Source: e.Source, Note: e.Note}

	if e.ExpiresAt != nil {
		f.ExpiresAt = e.ExpiresAt.Format("2006-01-02")
	}

	h.renderForm(w, r, f)
}

// updateEntry cập nhật một entry từ form.
func (h *Handler) updateEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := entryID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}

	f, in, err := parseEntryForm(r)
	f.ID = id

	if err != nil {
		f.Error = userMessage(err)
		h.renderForm(w, r, f)
		return
	}

	// Giá trị có thể được sửa: chuẩn hóa lại với type/match_type của entry hiện tại (form khóa hai trường này).
	key, err := normalize.NormalizeEntry(normalize.Type(f.Type), normalize.MatchType(f.MatchType), f.Value, h.Cfg.DefaultRegion)
	if err != nil {
		f.Error = userMessage(err)
		h.renderForm(w, r, f)
		return
	}

	wctx, wcancel := writeCtx(r)
	defer wcancel()

	if _, err := h.Store.UpdateEntryKey(wctx, id, in, &key, h.actorFrom(r)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}

		if errors.Is(err, store.ErrDuplicate) {
			f.Error = "Giá trị này đã có trong danh sách (entry khác)."
			h.renderFormStatus(w, r, http.StatusConflict, f)
			return
		}

		if errors.Is(err, normalize.ErrInvalid) {
			f.Error = userMessage(err)
			h.renderForm(w, r, f)
			return
		}

		h.serverError(w, r, err)
		return
	}

	h.afterWrite(r)
	w.Header().Set("HX-Redirect", "/admin/entries?flash=updated")
	w.WriteHeader(http.StatusNoContent)
}

// deleteEntry xóa một entry và ghi audit.
func (h *Handler) deleteEntry(w http.ResponseWriter, r *http.Request) {
	id, ok := entryID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}

	wctx, wcancel := writeCtx(r)
	defer wcancel()

	if err := h.Store.DeleteEntry(wctx, id, h.actorFrom(r)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			w.WriteHeader(http.StatusOK)
			return
		}

		h.serverError(w, r, err)
		return
	}

	h.afterWrite(r)
	w.WriteHeader(http.StatusOK)
}

// afterWrite đồng bộ changefeed ngay sau khi ghi entry để thay đổi có hiệu lực tức thì.
func (h *Handler) afterWrite(r *http.Request) {
	// Dữ liệu đã commit: đồng bộ filter của pod này cho trọn vẹn kể cả khi client đã rời trang (writeCtx).
	ctx, cancel := writeCtx(r)
	defer cancel()

	if err := h.Feed.SyncNow(ctx); err != nil {
		h.Log.Error("sync after write", "err", err)
	}
}

// userMessage đổi lỗi thành thông báo ngắn gọn để hiển thị cho người dùng.
func userMessage(err error) string {
	return strings.TrimPrefix(err.Error(), normalize.ErrInvalid.Error()+": ")
}

type checkData struct {
	Type   string
	Value  string
	Result any
	Err    string
	Lookup lookup // chỉ có khi tự nhận diện (Type = typeAuto)
}

// typeAuto là lựa chọn "Tự nhận diện" ở trang Check thử.
const typeAuto = "auto"

// checkPage hiển thị trang kiểm tra một giá trị.
func (h *Handler) checkPage(w http.ResponseWriter, r *http.Request) {
	h.render(w, http.StatusOK, "check", "layout", h.newPage(r, "Check thử", "check", checkData{Type: typeAuto}))
}

// checkSubmit xử lý form kiểm tra và hiển thị kết quả.
func (h *Handler) checkSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}

	d := checkData{Type: r.PostFormValue("type"), Value: r.PostFormValue("value")}
	typ := normalize.Type(d.Type)

	// Đổi "Tự nhận diện" thành loại thật trước khi check; loại chọn tay thì đi thẳng như cũ.
	if d.Type == "" || d.Type == typeAuto {
		l, err := h.resolveLookup(r.Context(), "", d.Value)
		if err != nil {
			h.serverError(w, r, err)
			return
		}

		d.Type, d.Lookup, typ = typeAuto, l, l.Type
		if l.Err != "" {
			d.Err = l.Err
			h.renderCheck(w, r, d)

			return
		}
	}

	res, err := h.Checker.Check(r.Context(), typ, d.Value)

	switch {
	case errors.Is(err, normalize.ErrInvalid):
		d.Err = userMessage(err)

	case err != nil:
		h.serverError(w, r, err)
		return

	default:
		d.Result = h.annotateWhitelist(r.Context(), typ, d.Value, res)
	}

	h.renderCheck(w, r, d)
}

// renderCheck hiển thị kết quả check: HTMX chỉ nhận phần kết quả, còn lại nhận cả trang.
func (h *Handler) renderCheck(w http.ResponseWriter, r *http.Request, d checkData) {
	pd := h.newPage(r, "Check thử", "check", d)

	if isHTMX(r) {
		h.render(w, http.StatusOK, "check", "check_result", pd)
		return
	}

	h.render(w, http.StatusOK, "check", "layout", pd)
}

// writeCtx trả context cho thao tác GHI của portal: tách khỏi việc client hủy request (rời trang ngay sau khi bấm Lưu)
// nhưng vẫn có hạn chót. Nếu dùng r.Context(), client hủy giữa chừng có thể làm COMMIT đã chạy trên Postgres mà
// handler vẫn nhận "context canceled" và trả 500, dù dữ liệu đã lưu.
func writeCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return detachedWriteCtx(r.Context())
}

// detachedWriteCtx là writeCtx cho nơi không có *http.Request (consumer Kafka).
func detachedWriteCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
}

const writeTimeout = 10 * time.Second

// annotateWhitelist chỉ dùng cho trang "Check thử" của admin. Đường check thật trả "an toàn" ngay khi filter báo không có,
// mà số WHITELIST thì không nằm trong filter, nên kết quả không cho biết số đó có entry WHITELIST. Trang admin tra thêm DB
// (chỉ khi kết quả là an toàn) để người vận hành thấy rõ. API công khai không bị ảnh hưởng (không thêm truy vấn DB).
func (h *Handler) annotateWhitelist(ctx context.Context, typ normalize.Type, raw string, res checker.Result) checker.Result {
	if res.Blacklisted || res.Whitelisted {
		return res
	}

	_, keys, err := normalize.Candidates(typ, raw, h.Cfg.DefaultRegion)
	if err != nil || len(keys) == 0 {
		return res
	}

	entries, err := h.Store.FindMatches(ctx, keys)
	if err != nil {
		h.Log.Warn("check page: whitelist lookup failed", "err", err)
		return res
	}

	for _, e := range entries {
		// Cùng quy tắc với checker: WHITELIST chỉ tính khi khớp khóa gốc, không qua khóa mở rộng (Key.Broadened).
		if e.Status != model.StatusWhitelist || !normalize.WhitelistEligible(keys, e.MatchType, e.Value) {
			continue
		}

		if res.Match == nil || e.RiskScore > res.Match.RiskScore {
			res.Whitelisted = true
			res.Match = &checker.Match{EntryID: e.ID, MatchType: e.MatchType, MatchedValue: e.Value,
				Category: e.Category, RiskScore: e.RiskScore, Status: e.Status}
		}
	}

	return res
}
