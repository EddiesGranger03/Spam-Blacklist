package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"vsf/internal/apikey"
	"vsf/internal/cache"
	"vsf/internal/changefeed"
	"vsf/internal/checker"
	"vsf/internal/config"
	"vsf/internal/filter"
	"vsf/internal/inspector"
	"vsf/internal/model"
	"vsf/internal/seal"
	"vsf/internal/store"
)

// Bộ test end-to-end cho POST /v1/ai/verdicts: app thật (Postgres thật, changefeed, filter, checker, Router), key tạo qua
// form admin, admin thao tác qua trang /admin/ai. Bỏ qua nếu không có TEST_DATABASE_URL; phần "server khác qua Pub/Sub"
// cần thêm TEST_REDIS_ADDR.

type aiE2E struct {
	a        *testApp
	adm      *session
	aiKey    string // scope ai_write
	checkKey string // scope check (mặc định)
	aiName   string
}

var aiKeyRe = regexp.MustCompile(`vsf_[a-z0-9]{8}_[a-z0-9]{32}`)

// makeKey tạo API key qua form admin với các scope cho trước (nil = không gửi scope -> mặc định check).
func makeKey(t *testing.T, adm *session, name string, scopes []string, maxBatch int) string {
	t.Helper()

	form := url.Values{"name": {name}, "rps_limit": {"10000"}, "daily_quota": {"0"}, "max_batch": {fmt.Sprint(maxBatch)}}
	for _, s := range scopes {
		form.Add("scopes", s)
	}

	r := adm.do("POST", "/admin/apikeys", form, nil)

	k := aiKeyRe.FindString(r.Body)
	if k == "" {
		i := strings.Index(r.Body, "flash err")
		t.Fatalf("no api key created: %d %.400s", r.Code, r.Body[max(i, 0):])
	}

	return k
}

func newAIE2E(t *testing.T) *aiE2E {
	t.Helper()

	a := newApp(t)

	// DB test có thể đã được package khác migrate trước khi có migration 009: Migrate idempotent, chạy lại cho chắc.
	if err := a.st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}

	adm := a.login(a.user(model.RoleAdmin))
	name := uniq("ai-team")

	return &aiE2E{a: a, adm: adm, aiName: name,
		aiKey:    makeKey(t, adm, name, []string{model.ScopeAIWrite}, 1000),
		checkKey: makeKey(t, adm, uniq("client"), nil, 0)}
}

type aiResp struct {
	Results []struct {
		Index     int    `json:"index"`
		Status    string `json:"status"`
		Reason    string `json:"reason"`
		EntryID   *int64 `json:"entry_id"`
		MatchType string `json:"match_type"`
		Value     string `json:"value"`
	} `json:"results"`
	Summary map[string]int `json:"summary"`
}

func (e *aiE2E) post(t *testing.T, key string, body string) (int, aiResp, string) {
	t.Helper()

	req, _ := http.NewRequest("POST", e.a.srv.URL+"/v1/ai/verdicts", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", key)

	r := e.a.anon().send(req)

	var out aiResp
	if r.Code == 200 {
		if err := json.Unmarshal([]byte(r.Body), &out); err != nil {
			t.Fatalf("bad json: %v %s", err, r.Body)
		}
	}

	return r.Code, out, r.Body
}

func items(it ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"items": it})
	return string(b)
}

func (e *aiE2E) checkURL(t *testing.T, base, value string) (blacklisted, whitelisted bool) {
	t.Helper()

	r := e.a.anon().do("GET", "/v1/check?type=url&value="+url.QueryEscape(value), nil, map[string]string{"X-API-Key": e.checkKey})
	if base != "" {
		req, _ := http.NewRequest("GET", base+"/v1/check?type=url&value="+url.QueryEscape(value), nil)
		req.Header.Set("X-API-Key", e.checkKey)
		r = e.a.anon().send(req)
	}

	var res struct{ Blacklisted, Whitelisted bool }
	if r.Code != 200 || json.Unmarshal([]byte(r.Body), &res) != nil {
		t.Fatalf("check %q: %d %s", value, r.Code, r.Body)
	}

	return res.Blacklisted, res.Whitelisted
}

// 1) Quyền: key không có ai_write -> 403; key chỉ ai_write không gọi được check; key cũ (mặc định check) check như cũ.
func TestAIVerdictsScopes(t *testing.T) {
	e := newAIE2E(t)
	body := items(map[string]any{"url": uniq("scope") + ".com", "verdict": "scam", "confidence": 0.9})

	if code, _, b := e.post(t, e.checkKey, body); code != http.StatusForbidden || !strings.Contains(b, "ai_write") {
		t.Fatalf("key không scope ai_write phải bị 403: %d %s", code, b)
	}

	r := e.a.anon().do("GET", "/v1/check?type=phone&value=0901234567", nil, map[string]string{"X-API-Key": e.aiKey})
	if r.Code != http.StatusForbidden {
		t.Fatalf("key chỉ có ai_write không được gọi /v1/check: %d %s", r.Code, r.Body)
	}

	if r := e.a.anon().do("GET", "/v1/check?type=phone&value=0901234567", nil, map[string]string{"X-API-Key": e.checkKey}); r.Code != 200 {
		t.Fatalf("key mặc định phải check được như cũ: %d %s", r.Code, r.Body)
	}

	if code, _, _ := e.post(t, "", body); code != http.StatusUnauthorized {
		t.Fatalf("không key -> 401, got %d", code)
	}

	// Trang API keys: chỉ admin đổi được scope; editor bị 403.
	keys, err := e.a.st.ListAPIKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	var checkID int64

	for _, k := range keys {
		if strings.HasPrefix(e.checkKey, "vsf_"+k.Prefix+"_") {
			checkID = k.ID
		}
	}

	ed := e.a.login(e.a.user(model.RoleEditor))
	if r := ed.do("POST", fmt.Sprintf("/admin/apikeys/%d/scopes", checkID), url.Values{"scopes": {"check", "ai_write"}}, nil); r.Code != http.StatusForbidden {
		t.Fatalf("editor không được đổi scope: %d", r.Code)
	}

	if r := e.adm.do("POST", fmt.Sprintf("/admin/apikeys/%d/scopes", checkID), url.Values{"scopes": {"check", "ai_write"}, "max_batch": {"500"}}, nil); r.Code != http.StatusSeeOther {
		t.Fatalf("admin đổi scope: %d %.300s", r.Code, r.Body)
	}

	if code, out, b := e.post(t, e.checkKey, body); code != 200 || out.Summary["created"] != 1 {
		t.Fatalf("sau khi cấp ai_write key phải ghi được ngay: %d %s", code, b)
	}

	if r := e.adm.do("POST", fmt.Sprintf("/admin/apikeys/%d/scopes", checkID), url.Values{"max_batch": {"0"}}, nil); r.Code != 200 || !strings.Contains(r.Body, "ít nhất một quyền") {
		t.Fatalf("bỏ hết scope phải bị từ chối: %d", r.Code)
	}

	page := e.adm.get("/admin/apikeys")
	if !strings.Contains(page.Body, `value="ai_write" checked`) || !strings.Contains(page.Body, "Lưu quyền") {
		t.Fatalf("trang API keys phải hiện scope: %.200s", page.Body)
	}

	var n int
	if err := e.a.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action='apikey.scopes' AND detail->>'id' = $1`,
		fmt.Sprint(checkID)).Scan(&n); err != nil || n != 1 {
		t.Fatalf("đổi scope phải có audit: n=%d err=%v", n, err)
	}
}

// 2) Lô hợp lệ: tạo entry đúng match_type suy ra, chặn qua /v1/check; gửi lại = không đổi gì (idempotent).
func TestAIVerdictsCreateAndIdempotent(t *testing.T) {
	e := newAIE2E(t)
	host := uniq("aiscam") + ".com"
	path := uniq("aipath") + ".com"
	query := uniq("aiq") + ".com"
	ext := uniq("ext-")

	body := items(
		map[string]any{"url": "https://" + host, "verdict": "scam", "confidence": 0.93, "reason": "giả mạo ngân hàng", "model": "m1", "external_id": ext},
		map[string]any{"url": path + "/login/verify", "verdict": "phishing", "confidence": 0.8},
		map[string]any{"url": query + "/pay?id=5", "verdict": "malware", "confidence": 0.7},
		map[string]any{"url": "www." + host, "verdict": "scam", "confidence": 0.93},
		map[string]any{"url": "not a url", "verdict": "scam", "confidence": 0.9},
		map[string]any{"url": host + "/x", "verdict": "evil", "confidence": 0.9},
		map[string]any{"url": host + "/y", "verdict": "scam"},
		map[string]any{"url": host + "/z", "verdict": "scam", "confidence": 1.5},
		map[string]any{"url": uniq("safe") + ".com", "verdict": "safe", "confidence": 0.99},
	)

	code, out, raw := e.post(t, e.aiKey, body)
	if code != 200 {
		t.Fatalf("%d %s", code, raw)
	}

	want := []struct{ status, mt string }{
		{"created", "domain"}, {"created", "prefix"}, {"created", "exact"}, {"skipped", "domain"},
		{"invalid", ""}, {"invalid", ""}, {"invalid", ""}, {"invalid", ""}, {"skipped", "domain"},
	}

	for i, w := range want {
		got := out.Results[i]
		if got.Status != w.status || (w.mt != "" && got.MatchType != w.mt) {
			t.Errorf("item %d: %+v, want %s/%s", i, got, w.status, w.mt)
		}
	}

	if !strings.HasPrefix(out.Results[3].Reason, "duplicate_in_batch") || out.Results[8].Reason != "recorded_safe" {
		t.Errorf("reasons: %q %q", out.Results[3].Reason, out.Results[8].Reason)
	}

	// Entry ghi đúng nguồn/category/risk, audit bởi actor ai:<tên key>.
	en, err := e.a.st.GetEntry(context.Background(), *out.Results[0].EntryID)
	if err != nil {
		t.Fatal(err)
	}

	if en.Status != model.StatusBlacklist || en.Category != "scam" || en.RiskScore != 93 || en.Source != "ai:"+e.aiName ||
		en.CreatedBy != "ai:"+e.aiName || !strings.Contains(en.Note, "giả mạo ngân hàng") {
		t.Fatalf("entry AI sai: %+v", en)
	}

	e.a.waitBlacklisted("", "url", host, true)

	for _, v := range []string{host + "/any", path + "/login/verify/step2", query + "/pay?id=5"} {
		if bl, _ := e.checkURL(t, "", v); !bl {
			t.Errorf("%q phải bị chặn", v)
		}
	}

	for _, v := range []string{path + "/about", query + "/pay?id=6"} {
		if bl, _ := e.checkURL(t, "", v); bl {
			t.Errorf("%q không được bị chặn (prefix/exact không chặn cả domain)", v)
		}
	}

	// Gửi lại đúng lô: không tạo/sửa gì.
	var before int
	_ = e.a.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE actor_email=$1`, "ai:"+e.aiName).Scan(&before)

	_, out2, raw2 := e.post(t, e.aiKey, body)
	if out2.Summary["created"] != 0 || out2.Summary["updated"] != 0 {
		t.Fatalf("gửi lại phải idempotent: %s", raw2)
	}

	if !strings.HasPrefix(out2.Results[0].Reason, "duplicate_external_id") || out2.Results[1].Reason != "unchanged" {
		t.Fatalf("lý do idempotent: %q %q", out2.Results[0].Reason, out2.Results[1].Reason)
	}

	var after int
	_ = e.a.pool.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE actor_email=$1`, "ai:"+e.aiName).Scan(&after)

	if after != before {
		t.Fatalf("gửi lại không được ghi thêm gì: audit %d -> %d", before, after)
	}

	// AI đổi ý trên entry của chính nó (category/risk) -> updated.
	_, out3, raw3 := e.post(t, e.aiKey, items(map[string]any{"url": path + "/login/verify", "verdict": "scam", "confidence": 0.95}))
	if out3.Summary["updated"] != 1 {
		t.Fatalf("AI cập nhật entry của chính nó: %s", raw3)
	}

	if en, _ := e.a.st.GetEntry(context.Background(), *out3.Results[0].EntryID); en.Category != "scam" || en.RiskScore != 95 {
		t.Fatalf("cập nhật sai: %+v", en)
	}
}

// 3) Admin thắng AI; whitelist không bị lật; thông báo xuất hiện và thao tác được; số điện thoại không bị ảnh hưởng.
func TestAIVerdictsAdminWinsAndNotifications(t *testing.T) {
	e := newAIE2E(t)
	ctx := context.Background()

	adminURL := uniq("adminown") + ".com"
	wlURL := uniq("wl") + ".com"
	aiURL := uniq("aiown") + ".com"
	phone := phone9()

	for _, c := range []struct{ typ, value, status string }{
		{"url", adminURL, model.StatusBlacklist}, {"url", wlURL, model.StatusWhitelist}, {"phone", phone, model.StatusBlacklist},
	} {
		if r := e.adm.do("POST", "/admin/entries", url.Values{"type": {c.typ}, "match_type": {""}, "value": {c.value}, "status": {c.status},
			"category": {"spam"}, "risk_score": {"40"}}, htmx); r.Code != 204 {
			t.Fatalf("admin create %s: %d %s", c.value, r.Code, r.Body)
		}
	}

	_, out, raw := e.post(t, e.aiKey, items(
		map[string]any{"url": adminURL, "verdict": "phishing", "confidence": 0.99, "reason": "r-admin"},
		map[string]any{"url": wlURL, "verdict": "scam", "confidence": 0.99, "reason": "r-wl"},
		map[string]any{"url": aiURL, "verdict": "scam", "confidence": 0.9, "reason": "r-ai"},
	))

	if out.Results[0].Status != "skipped" || !strings.HasPrefix(out.Results[0].Reason, "admin_owned") ||
		out.Results[1].Status != "skipped" || !strings.HasPrefix(out.Results[1].Reason, "whitelisted") ||
		out.Results[2].Status != "created" {
		t.Fatalf("admin thắng AI / whitelist: %s", raw)
	}

	adminEntryID, wlID, aiID := *out.Results[0].EntryID, *out.Results[1].EntryID, *out.Results[2].EntryID

	if en, _ := e.a.st.GetEntry(ctx, adminEntryID); en.Category != "spam" || en.RiskScore != 40 || en.Source != "" {
		t.Fatalf("entry của admin bị AI ghi đè: %+v", en)
	}

	if en, _ := e.a.st.GetEntry(ctx, wlID); en.Status != model.StatusWhitelist {
		t.Fatalf("whitelist bị lật: %+v", en)
	}

	if bl, _ := e.checkURL(t, "", wlURL); bl {
		t.Fatal("URL whitelist phải vẫn được cho qua")
	}

	// Admin sửa entry AI tạo -> từ đó entry là của admin: AI không sửa được nữa.
	if r := e.adm.do("PUT", fmt.Sprintf("/admin/entries/%d", aiID), url.Values{"type": {"url"}, "match_type": {"domain"}, "value": {aiURL},
		"status": {"BLACKLIST"}, "category": {"other"}, "risk_score": {"10"}}, htmx); r.Code >= 300 {
		t.Fatalf("admin update: %d %s", r.Code, r.Body)
	}

	_, out, raw = e.post(t, e.aiKey, items(map[string]any{"url": aiURL, "verdict": "malware", "confidence": 0.5}))
	if out.Results[0].Status != "skipped" || !strings.HasPrefix(out.Results[0].Reason, "admin_owned") {
		t.Fatalf("entry admin đã sửa không được bị AI ghi đè: %s", raw)
	}

	if en, _ := e.a.st.GetEntry(ctx, aiID); en.Category != "other" || en.RiskScore != 10 {
		t.Fatalf("AI ghi đè bản sửa của admin: %+v", en)
	}

	// Verdict safe cho URL đang bị chặn: không xóa gì, chỉ báo.
	_, out, raw = e.post(t, e.aiKey, items(map[string]any{"url": adminURL, "verdict": "safe", "confidence": 0.8}))
	if !strings.HasPrefix(out.Results[0].Reason, "safe_but_listed") {
		t.Fatalf("safe: %s", raw)
	}

	if bl, _ := e.checkURL(t, "", adminURL); !bl {
		t.Fatal("verdict safe không được gỡ entry")
	}

	// Gửi lại đề xuất bị bỏ qua: chỉ tăng hits, không thêm dòng thông báo.
	e.post(t, e.aiKey, items(map[string]any{"url": adminURL, "verdict": "phishing", "confidence": 0.99, "reason": "r-admin"}))

	var rows, hits int
	if err := e.a.pool.QueryRow(ctx, `SELECT count(*), max(hits) FROM ai_notifications WHERE entry_id=$1 AND action='conflict_admin'`,
		adminEntryID).Scan(&rows, &hits); err != nil || rows != 1 || hits != 2 {
		t.Fatalf("thông báo trùng phải gộp: rows=%d hits=%d err=%v", rows, hits, err)
	}

	// Trang AI: viewer bị chặn, editor thấy thông báo + số chưa xử lý trên menu.
	if r := e.a.login(e.a.user(model.RoleViewer)).get("/admin/ai"); r.Code != http.StatusForbidden {
		t.Fatalf("viewer không được vào trang AI: %d", r.Code)
	}

	ed := e.a.login(e.a.user(model.RoleEditor))
	page := ed.get("/admin/ai")

	for _, s := range []string{adminURL, wlURL, aiURL, "AI đề xuất khác", "entry đang WHITELIST", "AI đã thêm", "r-admin", `>AI <span class="tag warn" title="Thông báo AI chưa xử lý">`} {
		if !strings.Contains(page.Body, s) {
			t.Errorf("trang AI thiếu %q", s)
		}
	}

	notif := func(entryID int64, action string) int64 {
		t.Helper()

		var id int64
		if err := e.a.pool.QueryRow(ctx, `SELECT id FROM ai_notifications WHERE entry_id=$1 AND action=$2 AND acknowledged_at IS NULL`,
			entryID, action).Scan(&id); err != nil {
			t.Fatalf("notification %d/%s: %v", entryID, action, err)
		}

		return id
	}

	// Gỡ entry AI tạo (aiURL2) qua trang AI -> hết bị chặn, AI gửi lại không thêm lại.
	aiURL2 := uniq("aiown2") + ".com"
	_, out, _ = e.post(t, e.aiKey, items(map[string]any{"url": aiURL2, "verdict": "scam", "confidence": 0.9}))
	id2 := *out.Results[0].EntryID
	e.a.waitBlacklisted("", "url", aiURL2, true)

	if r := ed.do("POST", fmt.Sprintf("/admin/ai/%d/remove", notif(id2, "created")), url.Values{}, nil); r.Code != http.StatusSeeOther {
		t.Fatalf("remove: %d %s", r.Code, r.Body)
	}

	if _, err := e.a.st.GetEntry(ctx, id2); err == nil {
		t.Fatal("entry phải bị xóa")
	}

	e.a.waitBlacklisted("", "url", aiURL2, false)

	_, out, raw = e.post(t, e.aiKey, items(map[string]any{"url": aiURL2, "verdict": "scam", "confidence": 0.9}))
	if out.Results[0].Reason != "admin_removed" {
		t.Fatalf("AI không được thêm lại entry admin đã gỡ: %s", raw)
	}

	// Chuyển WHITELIST qua trang AI.
	aiURL3 := uniq("aiown3") + ".com"
	_, out, _ = e.post(t, e.aiKey, items(map[string]any{"url": aiURL3, "verdict": "scam", "confidence": 0.9}))
	id3 := *out.Results[0].EntryID

	if r := ed.do("POST", fmt.Sprintf("/admin/ai/%d/whitelist", notif(id3, "created")), url.Values{}, nil); r.Code != http.StatusSeeOther {
		t.Fatalf("whitelist: %d %s", r.Code, r.Body)
	}

	if en, _ := e.a.st.GetEntry(ctx, id3); en.Status != model.StatusWhitelist || en.Category != model.CategoryNone ||
		en.RiskScore != 0 || en.Source != "ai:"+e.aiName {
		t.Fatalf("phải thành WHITELIST none/0, giữ source: %+v", en)
	}

	e.a.waitBlacklisted("", "url", aiURL3, false)

	_, out, _ = e.post(t, e.aiKey, items(map[string]any{"url": aiURL3, "verdict": "scam", "confidence": 0.9}))
	if !strings.HasPrefix(out.Results[0].Reason, "whitelisted") {
		t.Fatalf("whitelist do admin chuyển không được bị AI lật: %+v", out.Results[0])
	}

	// Xác nhận: hết chưa xử lý; xác nhận lần 2 -> 409.
	nid := notif(adminEntryID, "conflict_admin")
	if r := ed.do("POST", fmt.Sprintf("/admin/ai/%d/ack", nid), url.Values{}, nil); r.Code != http.StatusSeeOther {
		t.Fatalf("ack: %d %s", r.Code, r.Body)
	}

	if r := ed.do("POST", fmt.Sprintf("/admin/ai/%d/ack", nid), url.Values{}, nil); r.Code != http.StatusConflict {
		t.Fatalf("ack lần 2 phải 409: %d", r.Code)
	}

	// Đề xuất y hệt mà admin đã xác nhận: không tạo thông báo mới.
	e.post(t, e.aiKey, items(map[string]any{"url": adminURL, "verdict": "phishing", "confidence": 0.99}))

	var open int
	_ = e.a.pool.QueryRow(ctx, `SELECT count(*) FROM ai_notifications WHERE entry_id=$1 AND action='conflict_admin' AND acknowledged_at IS NULL`,
		adminEntryID).Scan(&open)

	if open != 0 {
		t.Fatalf("đề xuất admin đã xem không được báo lại: %d", open)
	}

	// Audit mọi hành động của admin trên trang AI.
	for _, act := range []string{"ai.removed", "ai.whitelisted", "ai.ack"} {
		var n int
		if err := e.a.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action=$1 AND detail->>'notification_id' IS NOT NULL`, act).Scan(&n); err != nil || n == 0 {
			t.Errorf("thiếu audit %s (n=%d, err=%v)", act, n, err)
		}
	}

	// Số điện thoại không bị ảnh hưởng.
	if res, err := e.a.h.Checker.Check(ctx, "phone", phone); err != nil || !res.Blacklisted {
		t.Fatalf("phone phải vẫn bị chặn: %+v %v", res, err)
	}

	if code, out, _ := e.post(t, e.aiKey, items(map[string]any{"url": "tel:" + phone, "verdict": "scam", "confidence": 0.9})); code != 200 || out.Results[0].Status != "invalid" {
		t.Fatalf("endpoint AI chỉ nhận URL: %+v", out)
	}
}

// 4) Giới hạn: lô quá lớn -> 400, body quá lớn -> 413, JSON sai trường -> 400.
func TestAIVerdictsLimits(t *testing.T) {
	e := newAIE2E(t)
	small := makeKey(t, e.adm, uniq("small"), []string{model.ScopeAIWrite}, 3)

	many := make([]map[string]any, 4)
	for i := range many {
		many[i] = map[string]any{"url": uniq("lim") + fmt.Sprint(i) + ".com", "verdict": "scam", "confidence": 0.5}
	}

	// key rps 10000 (form) nên giới hạn là AI_MAX_BATCH; key "small" cũng rps 10000 -> đặt AI_MAX_BATCH=3 để thử.
	e.a.h.Cfg.AIMaxBatch = 3
	if code, _, b := e.post(t, small, items(many...)); code != 400 || !strings.Contains(b, "1 to 3") {
		t.Fatalf("lô vượt giới hạn: %d %s", code, b)
	}

	e.a.h.Cfg.AIMaxBatch = 0
	e.a.h.Cfg.AIMaxBodyBytes = 200
	if code, _, b := e.post(t, e.aiKey, items(many...)); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body quá lớn: %d %s", code, b)
	}

	e.a.h.Cfg.AIMaxBodyBytes = 0
	if code, _, _ := e.post(t, e.aiKey, `{"items":[{"url":"a.com","verdict":"scam","confidance":1}]}`); code != 400 {
		t.Fatalf("trường lạ phải 400: %d", code)
	}

	if code, _, _ := e.post(t, e.aiKey, `{"items":[]}`); code != 400 {
		t.Fatalf("lô rỗng phải 400: %d", code)
	}
}

// 5) Server khác (pod B, cùng Postgres, nhận thay đổi qua Redis Pub/Sub, poll DB 1 giờ/lần) thấy URL AI vừa ghi bị chặn
// trong vài ms; lô lớn (1000 mục) chạy được.
func TestAIVerdictsReachOtherServerViaPubSub(t *testing.T) {
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("TEST_REDIS_ADDR is not set")
	}

	e := newAIE2E(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	rdb := redis.NewClient(&redis.Options{Addr: addr, Password: os.Getenv("TEST_REDIS_PASSWORD")})
	t.Cleanup(func() { _ = rdb.Close() })

	ch := "vsf:test:ai:" + time.Now().Format("150405.000000")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.a.st.SetChangeNotifier(changefeed.NewPublisher(rdb, ch, log))
	t.Cleanup(func() { e.a.st.SetChangeNotifier(nil) })

	// Pod B.
	stB, err := store.New(ctx, os.Getenv("TEST_DATABASE_URL"), "", 4)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(stB.Close)

	sl, _ := seal.New("0123456789abcdef0123456789abcdef-data", "fedcba9876543210fedcba9876543210-pepper", 1)
	stB.SetSealer(sl)

	bmB := filter.NewManager()
	feedB := changefeed.New(stB, bmB, log)

	if err := feedB.Init(ctx, 10_000); err != nil {
		t.Fatal(err)
	}

	go feedB.RunSync(ctx, time.Hour, time.Hour) // chỉ Pub/Sub đánh thức được pod B
	go feedB.Subscribe(ctx, rdb, ch)

	for deadline := time.Now().Add(5 * time.Second); !feedB.Live(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("pod B không subscribe được")
		}
	}

	chkB := checker.New("VN", bmB, cache.Noop{}, stB, feedB)
	chkB.SetCacheSealer(sl)

	hB, err := New(Deps{Cfg: config.Config{SessionSecret: "app-test-session-secret-0123456789", DefaultRegion: "VN"}, Log: log,
		Store: stB, Checker: chkB, Feed: feedB, Bloom: bmB, APIKeys: apikey.NewService(stB, nil, 1000), Inspector: inspector.New(10)})
	if err != nil {
		t.Fatal(err)
	}

	srvB := httptest.NewServer(hB.Router())
	t.Cleanup(srvB.Close)

	target := uniq("pubsub") + ".com"
	if bl, _ := e.checkURL(t, srvB.URL, target); bl {
		t.Fatal("chưa ghi mà đã bị chặn")
	}

	start := time.Now()
	if _, out, raw := e.post(t, e.aiKey, items(map[string]any{"url": target, "verdict": "phishing", "confidence": 0.9})); out.Summary["created"] != 1 {
		t.Fatalf("%s", raw)
	}

	posted := time.Since(start)

	var seen time.Duration

	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		if bl, _ := e.checkURL(t, srvB.URL, target); bl {
			seen = time.Since(start) - posted
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("pod B không thấy entry AI qua Pub/Sub sau 3s (poll DB 1h nên chỉ Pub/Sub mới đưa tới)")
		}
	}

	t.Logf("POST /v1/ai/verdicts: %s; pod B thấy bị chặn sau thêm %s", posted, seen)

	if seen > 500*time.Millisecond {
		t.Fatalf("pod B thấy quá chậm: %s", seen)
	}

	// Lô lớn: 1000 mục trong một request.
	big := make([]map[string]any, 1000)
	for i := range big {
		big[i] = map[string]any{"url": fmt.Sprintf("%s-%d.com/p", uniq("big"), i), "verdict": "scam", "confidence": 0.6}
	}

	start = time.Now()
	code, out, raw := e.post(t, e.aiKey, items(big...))

	if code != 200 || out.Summary["created"] != 1000 {
		t.Fatalf("lô 1000: %d %.300s", code, raw)
	}

	t.Logf("lô 1000 mục: %s", time.Since(start))

	last := big[999]["url"].(string) + "/x"
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		if bl, _ := e.checkURL(t, srvB.URL, last); bl {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("pod B không thấy mục cuối của lô lớn")
		}
	}
}
