package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"vsf/internal/apikey"
	"vsf/internal/cache"
	"vsf/internal/checker"
	"vsf/internal/config"
	"vsf/internal/model"
	"vsf/internal/store"
)

func TestItemCost(t *testing.T) {
	deep := "https://a.example.test" + strings.Repeat("/seg", 16) + "?a=1"
	cases := []struct {
		typ, value string
		want       int
	}{
		{"phone", "+84912345678", 1},
		{"url", "https://example.com/", 1},
		{"url", "example.com", 1},
		{"url", "https://www.shop.example.com/a/b/c/d?x=1", 1}, // 4 tầng, 4 label: URL thường
		{"url", deep, 1 + (16-4)/2},
		{"url", "https://a.test" + strings.Repeat("/a", 990), 16},                               // ~1.000 tầng: trần
		{"url", "https://a.test/p/q/r/s/t/u/v/w?token=" + strings.Repeat("x", 1750), 1 + 2 + 5}, // ~1,8 KB
		{"url", "https://a.test\\a\\b\\c\\d\\e\\f", 2},                                          // gạch ngược tính như "/"
		{"url", "https://a.test/a%2Fb%2fc%2Fd%2Fe%2Ff", 2},                                      // %2f tính như "/"
		{"url", "https://a.b.c.d.e.f.example.test/", 1 + (8-4)/2},
	}

	for _, c := range cases {
		if got := itemCost(c.typ, c.value); got != c.want {
			t.Errorf("itemCost(%s, %.60q) = %d, want %d", c.typ, c.value, got, c.want)
		}
	}
}

type constFilter bool

func (f constFilter) Test(uint64) bool { return bool(f) }

type constEpoch string

func (e constEpoch) Epoch() string { return string(e) }

// apiTestHandler dựng Handler tối thiểu (không DB, không Redis): checker với filter luôn âm, rate limit trong bộ nhớ.
func apiTestHandler() *Handler {
	chk := checker.New("VN", constFilter(false), cache.Noop{}, nil, constEpoch("e"))
	return &Handler{Deps: Deps{APIKeys: apikey.NewService(nil, nil, 1000), Checker: chk}}
}

func postBatch(h *Handler, k *model.APIKey, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/check/batch", strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), apiKeyKey, k))
	w := httptest.NewRecorder()
	h.apiCheckBatch(w, r)

	return w
}

// U7: body > 1 MiB phải là 413 (trước đây 400 "invalid JSON body"); JSON sai vẫn 400.
func TestCheckBatchBodyTooLarge(t *testing.T) {
	h := apiTestHandler()
	k := &model.APIKey{ID: 1, RPSLimit: 1000}

	big := `{"items":[{"type":"url","value":"https://a.test/x"}],"region":"` + strings.Repeat("z", 1<<20+10) + `"}`
	if w := postBatch(h, k, big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body > 1 MiB: status %d (%s), want 413", w.Code, w.Body.String())
	}

	if w := postBatch(h, k, `{"items":[`); w.Code != http.StatusBadRequest {
		t.Fatalf("broken JSON: status %d, want 400", w.Code)
	}
}

// U5: lô URL sâu bị trừ theo chi phí. Key rps_limit=20: lô 2 URL 16-17 tầng (cost 7 + 7 = 14) qua; lô thứ hai cũng 14
// thì bị 429 vì xô chỉ còn ~6. Trước khi sửa mỗi lô chỉ tốn 2 đơn vị nên cả hai đều qua.
// Lô URL thường vẫn tốn đúng số mục: 20 mục qua ngay với xô 20.
func TestCheckBatchChargesDeepURLCost(t *testing.T) {
	deep := "https://a.example.test" + strings.Repeat("/seg", 16)
	body, _ := json.Marshal(map[string]any{"items": []checker.Item{{Type: "url", Value: deep}, {Type: "url", Value: deep + "/x"}}})

	h := apiTestHandler()
	k := &model.APIKey{ID: 7, RPSLimit: 20}

	if w := postBatch(h, k, string(body)); w.Code != http.StatusOK {
		t.Fatalf("first deep batch: %d %s", w.Code, w.Body.String())
	}

	if w := postBatch(h, k, string(body)); w.Code != http.StatusTooManyRequests {
		t.Fatalf("second deep batch: status %d, want 429 (cost-weighted)", w.Code)
	}

	short := make([]checker.Item, 20)
	for i := range short {
		short[i] = checker.Item{Type: "url", Value: "https://shop.example.com/a/b"}
	}

	body, _ = json.Marshal(map[string]any{"items": short})
	if w := postBatch(h, &model.APIKey{ID: 8, RPSLimit: 20}, string(body)); w.Code != http.StatusOK {
		t.Fatalf("20 short URLs with rps_limit=20: status %d, want 200 (cost 1 each)", w.Code)
	}
}

// Lô đắt hơn cỡ xô vẫn qua được một lần (kẹp ở cỡ xô) thay vì 429 mãi mãi.
func TestCheckBatchCostClampedToBurst(t *testing.T) {
	items := make([]checker.Item, 10)
	for i := range items {
		items[i] = checker.Item{Type: "url", Value: "https://a.test" + strings.Repeat("/a", 990)} // cost 16
	}

	body, _ := json.Marshal(map[string]any{"items": items})
	if w := postBatch(apiTestHandler(), &model.APIKey{ID: 9, RPSLimit: 100}, string(body)); w.Code != http.StatusOK {
		t.Fatalf("cost 160 > burst 100: status %d, want 200 (clamped)", w.Code)
	}
}

// fakeKeyStore là apikey.Store trong bộ nhớ: trả key hoặc lỗi theo prefix (không cần Postgres).
type fakeKeyStore struct {
	keys map[string]model.APIKey
	errs map[string]error
}

func (f fakeKeyStore) GetAPIKeyByPrefix(_ context.Context, prefix string) (model.APIKey, error) {
	if err, ok := f.errs[prefix]; ok {
		return model.APIKey{}, err
	}

	if k, ok := f.keys[prefix]; ok {
		return k, nil
	}

	return model.APIKey{}, store.ErrNotFound
}

func (fakeKeyStore) TouchAPIKeys(context.Context, []int64) error { return nil }

func testKey(prefix string) (full string, hash []byte) {
	secret := strings.Repeat("s", 32)
	return "vsf_" + prefix + "_" + secret, apikey.HashSecret(secret)
}

// apiAuth: mọi nhánh lỗi của Authenticate ánh xạ đúng mã HTTP; key hợp lệ đi tiếp với key trong context.
func TestAPIAuthStatusCodes(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	good, gh := testKey("goodgood")
	revoked, rh := testKey("revoked1")
	expired, eh := testKey("expired1")
	dbDown, _ := testKey("dbdown11")
	unknown, _ := testKey("unknown1")

	fs := fakeKeyStore{
		keys: map[string]model.APIKey{
			"goodgood": {ID: 1, Status: "active", KeyHash: gh, Scopes: []string{model.ScopeCheck}},
			"revoked1": {ID: 2, Status: "revoked", KeyHash: rh},
			"expired1": {ID: 3, Status: "active", KeyHash: eh, ExpiresAt: &past},
		},
		errs: map[string]error{"dbdown11": errors.New("connection refused")},
	}
	h := &Handler{Deps: Deps{APIKeys: apikey.NewService(fs, nil, 1000)}}
	h.Log = slog.New(slog.NewTextHandler(io.Discard, nil))

	var gotKey *model.APIKey

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { gotKey = apiKeyFrom(r); w.WriteHeader(http.StatusOK) })
	mw := h.apiAuth(next)

	cases := []struct {
		name, header, value string
		want                int
	}{
		{"missing", "", "", http.StatusUnauthorized},
		{"malformed", "X-API-Key", "garbage", http.StatusUnauthorized},
		{"unknown prefix", "X-API-Key", unknown, http.StatusUnauthorized},
		{"wrong secret", "X-API-Key", "vsf_goodgood_" + strings.Repeat("x", 32), http.StatusUnauthorized},
		{"revoked", "X-API-Key", revoked, http.StatusForbidden},
		{"expired", "X-API-Key", expired, http.StatusForbidden},
		{"db down", "X-API-Key", dbDown, http.StatusServiceUnavailable},
		{"valid header", "X-API-Key", good, http.StatusOK},
		{"valid bearer", "Authorization", "Bearer " + good, http.StatusOK},
		{"bearer wrong scheme", "Authorization", "Basic " + good, http.StatusUnauthorized},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotKey = nil
			r := httptest.NewRequest(http.MethodGet, "/v1/check", nil)
			if c.header != "" {
				r.Header.Set(c.header, c.value)
			}

			w := httptest.NewRecorder()
			mw.ServeHTTP(w, r)

			if w.Code != c.want {
				t.Fatalf("status %d (%s), want %d", w.Code, w.Body.String(), c.want)
			}

			if c.want == http.StatusUnauthorized && w.Header().Get("WWW-Authenticate") == "" {
				t.Error("401 without WWW-Authenticate")
			}

			if (c.want == http.StatusOK) != (gotKey != nil) {
				t.Errorf("next called = %v, want %v", gotKey != nil, c.want == http.StatusOK)
			}

			if c.want != http.StatusOK && !strings.Contains(w.Body.String(), `"error"`) {
				t.Errorf("error body is not JSON {error}: %s", w.Body.String())
			}
		})
	}

	// "db down" không được lộ chi tiết lỗi DB ra ngoài.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-API-Key", dbDown)
	w := httptest.NewRecorder()
	mw.ServeHTTP(w, r)

	if strings.Contains(w.Body.String(), "connection refused") {
		t.Errorf("DB error leaked to client: %s", w.Body.String())
	}
}

// AUTH_DISABLED: không cần header, key ẩn danh có mọi scope.
func TestAPIAuthDisabledUsesAnonymousKey(t *testing.T) {
	h := &Handler{Deps: Deps{Cfg: config.Config{AuthDisabled: true}}}

	var k *model.APIKey

	w := httptest.NewRecorder()
	h.apiAuth(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { k = apiKeyFrom(r) })).
		ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))

	if k == nil || k.Name != "dev-anonymous" || !k.HasScope(model.ScopeAIWrite) || !k.HasScope(model.ScopeCheck) {
		t.Fatalf("anonymous key = %+v", k)
	}
}

func TestRequireScope(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mw := requireScope(model.ScopeAIWrite)(ok)

	cases := []struct {
		name string
		key  *model.APIKey
		want int
	}{
		{"no key", nil, http.StatusForbidden},
		{"check only", &model.APIKey{ID: 1, Scopes: []string{model.ScopeCheck}}, http.StatusForbidden},
		{"ai_write", &model.APIKey{ID: 2, Scopes: []string{model.ScopeCheck, model.ScopeAIWrite}}, http.StatusOK},
	}

	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, "/v1/ai/verdicts", nil)
		if c.key != nil {
			r = r.WithContext(context.WithValue(r.Context(), apiKeyKey, c.key))
		}

		w := httptest.NewRecorder()
		mw.ServeHTTP(w, r)

		if w.Code != c.want {
			t.Errorf("%s: status %d, want %d", c.name, w.Code, c.want)
		}
	}
}

// Validate input của POST /v1/check/batch: field lạ, lô rỗng, lô quá lớn đều 400 và không trừ rate limit.
func TestCheckBatchInputValidation(t *testing.T) {
	h := apiTestHandler()
	k := &model.APIKey{ID: 11, RPSLimit: 1000}

	tooMany := make([]checker.Item, checker.MaxBatch+1)
	for i := range tooMany {
		tooMany[i] = checker.Item{Type: "phone", Value: "0912345678"}
	}

	big, _ := json.Marshal(map[string]any{"items": tooMany})

	cases := []struct{ name, body string }{
		{"empty body", ""},
		{"not an object", `[1,2,3]`},
		{"unknown field", `{"items":[{"type":"url","value":"a.test"}],"evil":1}`},
		{"no items", `{"items":[]}`},
		{"missing items", `{"region":"VN"}`},
		{"too many items", string(big)},
		{"wrong type", `{"items":"a.test"}`},
	}

	for _, c := range cases {
		if w := postBatch(h, k, c.body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d (%s), want 400", c.name, w.Code, w.Body.String())
		}
	}
}

// Rate limit trên /v1/check/batch: hết xô thì 429 kèm Retry-After.
func TestCheckBatchRateLimitedHasRetryAfter(t *testing.T) {
	h := apiTestHandler()
	k := &model.APIKey{ID: 12, RPSLimit: 1}
	body := `{"items":[{"type":"phone","value":"0912345678"}]}`

	var last *httptest.ResponseRecorder
	for range 5 {
		last = postBatch(h, k, body)
	}

	if last.Code != http.StatusTooManyRequests || last.Header().Get("Retry-After") == "" {
		t.Fatalf("status %d Retry-After=%q, want 429 with Retry-After", last.Code, last.Header().Get("Retry-After"))
	}
}

func postVerdicts(h *Handler, k *model.APIKey, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/ai/verdicts", strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), apiKeyKey, k))
	w := httptest.NewRecorder()
	h.apiAIVerdicts(w, r)

	return w
}

// Validate input của POST /v1/ai/verdicts (mọi nhánh trước khi chạm DB).
func TestAIVerdictsInputValidation(t *testing.T) {
	h := apiTestHandler()
	h.Cfg.AIMaxBodyBytes = 512
	h.Cfg.AIMaxBatch = 3
	k := &model.APIKey{ID: 21, RPSLimit: 1000, Scopes: []string{model.ScopeAIWrite}}

	item := `{"url":"https://a.test/","verdict":"scam","confidence":0.9}`

	cases := []struct {
		name, body string
		want       int
	}{
		{"broken JSON", `{"items":[`, http.StatusBadRequest},
		{"unknown field", `{"items":[` + item + `],"x":1}`, http.StatusBadRequest},
		{"unknown item field", `{"items":[{"url":"a.test","bogus":true}]}`, http.StatusBadRequest},
		{"no items", `{"items":[]}`, http.StatusBadRequest},
		{"over batch limit", `{"items":[` + strings.Repeat(item+",", 3) + item + `]}`, http.StatusBadRequest},
		{"body too large", `{"items":[{"url":"https://a.test/` + strings.Repeat("a", 600) + `"}]}`, http.StatusRequestEntityTooLarge},
	}

	for _, c := range cases {
		if w := postVerdicts(h, k, c.body); w.Code != c.want {
			t.Errorf("%s: status %d (%s), want %d", c.name, w.Code, w.Body.String(), c.want)
		}
	}
}

func TestAIQueueLimitValidation(t *testing.T) {
	h := apiTestHandler()
	k := &model.APIKey{ID: 22, RPSLimit: 1000}

	for _, v := range []string{"0", "-1", "abc", strconv.Itoa(aiQueueMaxLimit + 1), "1.5"} {
		r := httptest.NewRequest(http.MethodGet, "/v1/ai/queue?limit="+url.QueryEscape(v), nil)
		r = r.WithContext(context.WithValue(r.Context(), apiKeyKey, k))
		w := httptest.NewRecorder()
		h.apiAIQueue(w, r)

		if w.Code != http.StatusBadRequest {
			t.Errorf("limit=%q: status %d, want 400", v, w.Code)
		}
	}
}

func TestPrepareAIItem(t *testing.T) {
	h := apiTestHandler()
	f := func(v float64) *float64 { return &v }

	cases := []struct {
		name       string
		it         aiVerdictItem
		wantReject string // chuỗi con; "" = hợp lệ
		wantVerd   string
		wantCat    string
	}{
		{"pre-rejected", aiVerdictItem{reject: "queue row gone"}, "queue row gone", "", ""},
		{"no confidence", aiVerdictItem{URL: "a.test", Verdict: "scam"}, "confidence is required", "", ""},
		{"confidence > 1", aiVerdictItem{URL: "a.test", Verdict: "scam", Confidence: f(1.01)}, "between 0 and 1", "", ""},
		{"confidence < 0", aiVerdictItem{URL: "a.test", Verdict: "scam", Confidence: f(-0.1)}, "between 0 and 1", "", ""},
		{"confidence NaN", aiVerdictItem{URL: "a.test", Verdict: "scam", Confidence: f(math.NaN())}, "between 0 and 1", "", ""},
		{"reason too long", aiVerdictItem{URL: "a.test", Verdict: "scam", Confidence: f(.5), Reason: strings.Repeat("r", aiMaxReasonBytes+1)}, "reason", "", ""},
		{"reason bad utf8", aiVerdictItem{URL: "a.test", Verdict: "scam", Confidence: f(.5), Reason: "\xff\xfe"}, "reason", "", ""},
		{"model too long", aiVerdictItem{URL: "a.test", Verdict: "scam", Confidence: f(.5), Model: strings.Repeat("m", aiMaxModelBytes+1)}, "model", "", ""},
		{"external id ctrl", aiVerdictItem{URL: "a.test", Verdict: "scam", Confidence: f(.5), ExternalID: "id\n1"}, "external_id", "", ""},
		{"unknown verdict", aiVerdictItem{URL: "a.test", Verdict: "evil", Confidence: f(.5)}, "verdict must be one of", "", ""},
		{"bad url", aiVerdictItem{URL: "", Verdict: "safe", Confidence: f(.5)}, "?", "", ""},
		{"scam ok", aiVerdictItem{URL: "https://scam.test/", Verdict: " SCAM ", Confidence: f(.87)}, "", "scam", "scam"},
		{"safe ok", aiVerdictItem{URL: "https://ok.test/", Verdict: "safe", Confidence: f(0)}, "", "safe", ""},
		{"needs admin downgraded", aiVerdictItem{URL: "https://shared.test/", Verdict: "phishing", Confidence: f(1), needsAdmin: true}, "", aiVerdictSuspicious, ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, reject := h.prepareAIItem(3, c.it)

			if c.wantReject == "?" {
				if reject == "" {
					t.Fatal("want a rejection")
				}

				return
			}

			if !strings.Contains(reject, c.wantReject) || (c.wantReject == "") != (reject == "") {
				t.Fatalf("reject = %q, want containing %q", reject, c.wantReject)
			}

			if reject != "" {
				return
			}

			if p.verdict != c.wantVerd || p.category != c.wantCat || p.idx != 3 {
				t.Fatalf("got verdict=%q cat=%q idx=%d", p.verdict, p.category, p.idx)
			}

			if want := int(math.Round(*c.it.Confidence * 100)); p.risk != want {
				t.Errorf("risk %d, want %d", p.risk, want)
			}
		})
	}
}

func TestAISmallHelpers(t *testing.T) {
	if !printableASCII("abc-123 ~") || printableASCII("a\x7f") || printableASCII("é") || !printableASCII("") {
		t.Error("printableASCII")
	}

	if truncate("abcdef", 3) != "abc" || truncate("ab", 3) != "ab" {
		t.Error("truncate")
	}

	if reviewLevelName(0) != "sample" || reviewLevelName(-5) != "sample" || reviewLevelName(1) == "sample" {
		t.Error("reviewLevelName")
	}

	if reviewLevelName(99) != reviewLevelName(2) {
		t.Error("reviewLevelName must clamp to the highest level")
	}

	ctx, cancel := context.WithCancel(context.Background())
	if aiStopReason(ctx, time.Now().Add(time.Hour)) != "" {
		t.Error("aiStopReason: fresh ctx should continue")
	}

	if !strings.HasPrefix(aiStopReason(ctx, time.Now().Add(-time.Second)), "batch_time_budget") {
		t.Error("aiStopReason: budget")
	}

	cancel()

	if !strings.HasPrefix(aiStopReason(ctx, time.Now().Add(time.Hour)), "request_canceled") {
		t.Error("aiStopReason: canceled")
	}
}

func TestAIBatchLimit(t *testing.T) {
	h := &Handler{Deps: Deps{Cfg: config.Config{AIMaxBatch: 100}}}

	cases := []struct {
		rps, maxBatch, cfgRPS, want int
	}{
		{0, 0, 0, 100},    // không cấu hình gì: bằng AI_MAX_BATCH
		{10, 0, 0, 10},    // xô token nhỏ hơn: kẹp
		{10, 50, 0, 50},   // max_batch nới burst
		{1000, 0, 0, 100}, // không vượt AI_MAX_BATCH
		{0, 0, 20, 20},    // dùng RATE_LIMIT_RPS mặc định
	}

	for _, c := range cases {
		h.Cfg.RateLimitRPS = c.cfgRPS
		if got := h.aiBatchLimit(&model.APIKey{RPSLimit: c.rps, MaxBatch: c.maxBatch}); got != c.want {
			t.Errorf("%+v: got %d", c, got)
		}
	}
}

func TestFormScopesAndMaxBatch(t *testing.T) {
	h := &Handler{Deps: Deps{Cfg: config.Config{AIMaxBatch: 1000}}}
	form := func(vals url.Values) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		_ = r.ParseForm()

		return r
	}

	if s, msg := h.formScopes(form(url.Values{}), true); msg != "" || len(s) != 1 || s[0] != model.ScopeCheck {
		t.Errorf("default scopes = %v %q", s, msg)
	}

	if _, msg := h.formScopes(form(url.Values{}), false); msg == "" {
		t.Error("empty scopes on edit must be an error")
	}

	if _, msg := h.formScopes(form(url.Values{"scopes": {"check", "root"}}), true); !strings.Contains(msg, "root") {
		t.Errorf("invalid scope msg = %q", msg)
	}

	if s, msg := h.formScopes(form(url.Values{"scopes": {"check", "ai_write"}}), false); msg != "" || len(s) != 2 {
		t.Errorf("valid scopes = %v %q", s, msg)
	}

	check := []string{model.ScopeCheck}
	ai := []string{model.ScopeCheck, model.ScopeAIWrite}

	mb := []struct {
		v      string
		scopes []string
		want   int
		bad    bool
	}{
		{"", check, 0, false},
		{" 50 ", check, 50, false},
		{"0", check, 0, false},
		{"-1", check, 0, true},
		{"abc", check, 0, true},
		{strconv.Itoa(checker.MaxBatch + 1), check, 0, true},
		{strconv.Itoa(checker.MaxBatch + 1), ai, checker.MaxBatch + 1, false},
		{"1001", ai, 0, true},
	}

	for _, c := range mb {
		n, msg := h.formMaxBatch(form(url.Values{"max_batch": {c.v}}), c.scopes)
		if n != c.want || (msg != "") != c.bad {
			t.Errorf("max_batch=%q scopes=%v: got %d %q", c.v, c.scopes, n, msg)
		}
	}
}
