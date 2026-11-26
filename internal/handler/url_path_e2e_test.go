package handler

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"vsf/internal/model"
)

// urlE2E dựng app thật (Postgres + changefeed + filter + checker + router), một admin đã đăng nhập và một API key.
type urlE2E struct {
	a   *testApp
	adm *session
	key string
}

func newURLE2E(t *testing.T) *urlE2E {
	t.Helper()

	a := newApp(t)
	adm := a.login(a.user(model.RoleAdmin))

	r := adm.do("POST", "/admin/apikeys", url.Values{"name": {uniq("url")}, "rps_limit": {"10000"}, "daily_quota": {"0"}}, nil)

	i := strings.Index(r.Body, "vsf_")
	if i < 0 {
		t.Fatalf("no api key created: %d %.300s", r.Code, r.Body)
	}

	return &urlE2E{a: a, adm: adm, key: r.Body[i : i+45]}
}

// create tạo entry qua form admin (đúng đường NormalizeEntry của production) và trả về phản hồi.
func (e *urlE2E) create(typ, mt, value, status string) reply {
	return e.adm.do("POST", "/admin/entries", url.Values{"type": {typ}, "match_type": {mt}, "value": {value}, "status": {status},
		"category": {"phishing"}, "risk_score": {"90"}}, map[string]string{"HX-Request": "true"})
}

func (e *urlE2E) mustCreate(t *testing.T, mt, value string) {
	t.Helper()

	if r := e.create("url", mt, value, model.StatusBlacklist); r.Code != 204 {
		t.Fatalf("create %s %q: %d %.300s", mt, value, r.Code, r.Body)
	}
}

// check gọi GET /v1/check như client thật và trả về (blacklisted, mã HTTP).
func (e *urlE2E) check(t *testing.T, value string) (bool, int) {
	t.Helper()

	r := e.a.anon().do("GET", "/v1/check?type=url&value="+url.QueryEscape(value), nil, map[string]string{"X-API-Key": e.key})
	if r.Code != 200 {
		return false, r.Code
	}

	var res struct {
		Blacklisted bool `json:"blacklisted"`
	}

	if err := json.Unmarshal([]byte(r.Body), &res); err != nil {
		t.Fatalf("bad json %q: %v", r.Body, err)
	}

	return res.Blacklisted, r.Code
}

// End-to-end: entry prefix/exact tạo từ form admin chặn mọi biến thể lách qua /v1/check, không chặn đường dẫn khác,
// và domain sạch + path độc không làm cả domain bị chặn.
func TestAppURLPathMatchingEndToEnd(t *testing.T) {
	e := newURLE2E(t)
	bad := uniq("luadao") + ".com"
	good := uniq("goodsite") + ".com"

	e.mustCreate(t, "prefix", bad+"/x")
	e.mustCreate(t, "exact", good+"/uploads/evil.exe")
	e.a.waitBlacklisted("", "url", bad+"/x", true)
	e.a.waitBlacklisted("", "url", good+"/uploads/evil.exe", true)

	blocked := []string{
		bad + "/x", bad + "/x/y", bad + "/X", bad + "/x/", bad + "//x", bad + "/./x", bad + "/a/../x", bad + "/%78",
		bad + "/x?q=1", bad + "/x#frag", "https://" + bad + "/x", "https://" + bad + ":443/x", "https://" + bad + ":0443/x",
		"http://" + bad + ":8080/x", "user@" + bad + "/x", "www." + bad + "/x", strings.ToUpper("www."+bad) + "/x",
		bad + "/x%2Fy", bad + "/x?u=https://a.com", bad + "/\tx", bad + "/x" + strings.Repeat("/deep", 40),
		strings.Replace(bad, ".", "。", 1) + "/x",
		good + "/uploads/evil.exe", "https://www." + good + "/Uploads//evil.exe?download=1#x", good + "/uploads%2Fevil.exe",
	}

	for _, v := range blocked {
		if got, code := e.check(t, v); !got {
			t.Errorf("LÁCH ĐƯỢC qua /v1/check: %q -> blacklisted=false (HTTP %d)", v, code)
		}
	}

	allowed := []string{bad + "/xy", bad + "/y", bad, bad + "/x/../y", "m." + bad + "/x",
		good, good + "/", good + "/uploads", good + "/uploads/good.exe", good + "/uploads/evil.exe/more", "cdn." + good + "/uploads/evil.exe"}

	for _, v := range allowed {
		if got, code := e.check(t, v); got || code != 200 {
			t.Errorf("CHẶN NHẦM qua /v1/check: %q -> blacklisted=%v (HTTP %d)", v, got, code)
		}
	}
}

// Form admin: URL có path mà để match_type mặc định (domain) không bị lưu thành domain (sẽ chặn cả domain sạch) cũng
// không lưu lặng lẽ, mà hiện lại form với prefix (có query thì exact) được chọn sẵn để admin xác nhận. Số điện thoại không
// đổi hành vi: match_type mặc định vẫn tạo entry exact ngay.
func TestAdminFormSuggestsURLMatchType(t *testing.T) {
	e := newURLE2E(t)
	host := uniq("suggest") + ".com"

	r := e.create("url", "", host+"/uploads/evil.exe", model.StatusBlacklist)
	if r.Code != 200 || !strings.Contains(r.Body, `value="prefix" selected`) || !strings.Contains(r.Body, "KHÔNG chặn phần còn lại của "+host) {
		t.Fatalf("path + mặc định phải đề xuất prefix: %d %.600s", r.Code, r.Body)
	}

	if got, _ := e.check(t, host+"/uploads/evil.exe"); got {
		t.Fatal("đề xuất không được tự lưu entry")
	}

	r = e.create("url", "", host+"/item?id=5", model.StatusBlacklist)
	if r.Code != 200 || !strings.Contains(r.Body, `value="exact" selected`) {
		t.Fatalf("query + mặc định phải đề xuất exact: %d %.600s", r.Code, r.Body)
	}

	// Admin xác nhận đề xuất (form gửi lại với match_type đã chọn sẵn) -> entry được tạo và chặn đúng path đó.
	e.mustCreate(t, "prefix", host+"/uploads/evil.exe")
	e.a.waitBlacklisted("", "url", host+"/uploads/evil.exe/v2", true)

	if got, _ := e.check(t, host+"/about"); got {
		t.Fatal("prefix trên path độc không được chặn cả domain")
	}

	// Host trơn + mặc định vẫn là domain như trước.
	if r := e.create("url", "", "other-"+host, model.StatusBlacklist); r.Code != 204 {
		t.Fatalf("host trơn + mặc định phải tạo entry domain: %d %.300s", r.Code, r.Body)
	}

	// Số điện thoại: mặc định vẫn tạo ngay.
	if r := e.create("phone", "", phone9(), model.StatusBlacklist); r.Code != 204 {
		t.Fatalf("phone + mặc định phải tạo entry ngay: %d %.300s", r.Code, r.Body)
	}

	// Entry prefix quá sâu bị từ chối với thông báo rõ ràng.
	r = e.create("url", "prefix", host+strings.Repeat("/a", 17), model.StatusBlacklist)
	if r.Code != 200 || !strings.Contains(r.Body, "more than 16 path segments") {
		t.Fatalf("prefix 17 tầng phải bị từ chối: %d %.300s", r.Code, r.Body)
	}
}

// Khóa mở rộng (exact bỏ query, host bỏ port, path giải mã %2F) chỉ dùng để khớp BLACKLIST. Qua HTTP thật:
// whitelist exact "site/redirect" + blacklist domain "site" -> "site/redirect?to=evil.com" bị CHẶN (không open redirect),
// "site/redirect" vẫn được whitelist; blacklist exact không query vẫn chặn "?download=1".
func TestAppWhitelistDoesNotUseBroadenedKeys(t *testing.T) {
	e := newURLE2E(t)
	site := uniq("site") + ".com"
	dl := uniq("dl") + ".com"

	e.mustCreate(t, "domain", site)
	e.mustCreate(t, "exact", dl+"/uploads/evil.exe")

	if r := e.create("url", "exact", site+"/redirect", model.StatusWhitelist); r.Code != 204 {
		t.Fatalf("whitelist exact: %d %.300s", r.Code, r.Body)
	}

	e.a.waitBlacklisted("", "url", site+"/other", true)
	e.a.waitBlacklisted("", "url", dl+"/uploads/evil.exe", true)

	whitelisted := func(v string) (bool, bool) {
		t.Helper()

		r := e.a.anon().do("GET", "/v1/check?type=url&value="+url.QueryEscape(v), nil, map[string]string{"X-API-Key": e.key})

		var res struct{ Blacklisted, Whitelisted bool }
		if r.Code != 200 || json.Unmarshal([]byte(r.Body), &res) != nil {
			t.Fatalf("%q: %d %s", v, r.Code, r.Body)
		}

		return res.Blacklisted, res.Whitelisted
	}

	for _, v := range []string{site + "/redirect?to=evil.com", "http://" + site + ":8080/redirect", site + "/redirect%2F..%2Fevil"} {
		if bl, wl := whitelisted(v); !bl || wl {
			t.Errorf("%q: blacklisted=%v whitelisted=%v; whitelist không được thắng qua khóa mở rộng", v, bl, wl)
		}
	}

	for _, v := range []string{site + "/redirect", "https://www." + site + "/redirect/?utm_source=x"} {
		if bl, wl := whitelisted(v); bl || !wl {
			t.Errorf("%q: blacklisted=%v whitelisted=%v; khóa gốc phải được whitelist", v, bl, wl)
		}
	}

	if bl, _ := whitelisted(dl + "/uploads/evil.exe?download=1"); !bl {
		t.Error("blacklist exact không query phải chặn ?download=1")
	}
}
