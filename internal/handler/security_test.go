package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"vsf/internal/config"
	"vsf/internal/model"
)

// newSecHandler tạo Handler test với danh sách proxy và token metrics cho trước.
func newSecHandler(t *testing.T, proxies, token string) *Handler {
	t.Helper()

	nets, err := config.ParseCIDRs(proxies)
	if err != nil {
		t.Fatal(err)
	}

	return &Handler{Deps: Deps{Cfg: config.Config{TrustedProxies: nets, MetricsToken: token}}}
}

// TestClientIP kiểm tra clientIP với các trường hợp X-Forwarded-For.
func TestClientIP(t *testing.T) {
	cases := []struct {
		name, proxies, remote string
		xff                   []string
		want                  string
	}{
		{"no trusted config ignores XFF", "", "203.0.113.9:1234", []string{"1.1.1.1"}, "203.0.113.9"},
		{"untrusted peer cannot spoof", "10.0.0.0/8", "203.0.113.9:1234", []string{"1.1.1.1"}, "203.0.113.9"},
		{"trusted peer uses XFF", "10.0.0.0/8", "10.0.0.2:80", []string{"198.51.100.7"}, "198.51.100.7"},
		{"spoofed left hop ignored", "10.0.0.0/8", "10.0.0.2:80", []string{"6.6.6.6, 198.51.100.7"}, "198.51.100.7"},
		{"multi trusted hops", "10.0.0.0/8", "10.0.0.2:80", []string{"198.51.100.7, 10.0.0.5"}, "198.51.100.7"},
		{"multiple header lines", "10.0.0.0/8", "10.0.0.2:80", []string{"6.6.6.6", "198.51.100.7"}, "198.51.100.7"},
		{"garbage XFF falls back to peer", "10.0.0.0/8", "10.0.0.2:80", []string{"not-an-ip"}, "10.0.0.2"},
		{"trusted peer without XFF", "10.0.0.0/8", "10.0.0.2:80", nil, "10.0.0.2"},
		{"ipv6 client", "10.0.0.0/8", "10.0.0.2:80", []string{"2001:db8::1"}, "2001:db8::1"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newSecHandler(t, c.proxies, "")
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = c.remote

			for _, v := range c.xff {
				r.Header.Add("X-Forwarded-For", v)
			}

			if got := h.clientIP(r); got != c.want {
				t.Fatalf("got %s want %s", got, c.want)
			}
		})
	}
}

// TestMetricsAuth kiểm tra bảo vệ /metrics bằng token hoặc loopback.
func TestMetricsAuth(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })

	do := func(h *Handler, remote, auth string) int {
		r := httptest.NewRequest("GET", "/metrics", nil)
		r.RemoteAddr = remote

		if auth != "" {
			r.Header.Set("Authorization", auth)
		}

		w := httptest.NewRecorder()
		h.metricsAuth(ok).ServeHTTP(w, r)

		return w.Code
	}

	noTok := newSecHandler(t, "", "")
	if c := do(noTok, "127.0.0.1:1", ""); c != 200 {
		t.Fatalf("loopback without token: %d", c)
	}

	if c := do(noTok, "[::1]:1", ""); c != 200 {
		t.Fatalf("ipv6 loopback: %d", c)
	}

	if c := do(noTok, "203.0.113.9:1", ""); c != 403 {
		t.Fatalf("remote without token config: %d", c)
	}

	withTok := newSecHandler(t, "", "s3cret-token")
	for auth, want := range map[string]int{"": 401, "Bearer wrong": 401, "s3cret-token": 401, "Bearer s3cret-token": 200} {
		if c := do(withTok, "203.0.113.9:1", auth); c != want {
			t.Fatalf("auth %q: got %d want %d", auth, c, want)
		}
	}
}

func withSession(r *http.Request, s *model.Session) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sessKey, s))
}

// requireRole: không phiên hoặc vai trò thấp hơn -> 403; đủ vai trò -> đi tiếp.
func TestRequireRole(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mw := requireRole(model.RoleEditor)(ok)

	cases := []struct {
		sess *model.Session
		want int
	}{
		{nil, http.StatusForbidden},
		{&model.Session{Role: model.RoleViewer}, http.StatusForbidden},
		{&model.Session{Role: "root"}, http.StatusForbidden},
		{&model.Session{Role: model.RoleEditor}, http.StatusOK},
		{&model.Session{Role: model.RoleAdmin}, http.StatusOK},
	}

	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, "/admin/entries", nil)
		if c.sess != nil {
			r = withSession(r, c.sess)
		}

		w := httptest.NewRecorder()
		mw.ServeHTTP(w, r)

		if w.Code != c.want {
			t.Errorf("session %+v: status %d, want %d", c.sess, w.Code, c.want)
		}
	}
}

// csrfProtect: GET/HEAD/OPTIONS đi thẳng; request ghi cần phiên, cùng origin và token đúng (header hoặc form).
func TestCSRFProtect(t *testing.T) {
	h := &Handler{}
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mw := h.csrfProtect(ok)
	sess := &model.Session{Role: model.RoleAdmin, CSRFToken: "tok-123"}

	form := func(tok string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "http://vsf.test/admin/x", strings.NewReader(url.Values{"csrf_token": {tok}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		return r
	}

	cases := []struct {
		name string
		req  func() *http.Request
		want int
	}{
		{"GET passes", func() *http.Request { return httptest.NewRequest(http.MethodGet, "/admin/x", nil) }, http.StatusOK},
		{"HEAD passes", func() *http.Request { return httptest.NewRequest(http.MethodHead, "/admin/x", nil) }, http.StatusOK},
		{"POST no session", func() *http.Request { return form("tok-123") }, http.StatusForbidden},
		{"POST form token ok", func() *http.Request { return withSession(form("tok-123"), sess) }, http.StatusOK},
		{"POST form token wrong", func() *http.Request { return withSession(form("tok-999"), sess) }, http.StatusForbidden},
		{"POST no token", func() *http.Request { return withSession(form(""), sess) }, http.StatusForbidden},
		{"POST header token ok", func() *http.Request {
			r := withSession(httptest.NewRequest(http.MethodPost, "http://vsf.test/admin/x", nil), sess)
			r.Header.Set("X-CSRF-Token", "tok-123")
			return r
		}, http.StatusOK},
		{"DELETE cross origin", func() *http.Request {
			r := withSession(httptest.NewRequest(http.MethodDelete, "http://vsf.test/admin/x", nil), sess)
			r.Header.Set("X-CSRF-Token", "tok-123")
			r.Header.Set("Origin", "https://evil.test")
			return r
		}, http.StatusForbidden},
		{"POST cross-site fetch", func() *http.Request {
			r := withSession(httptest.NewRequest(http.MethodPost, "http://vsf.test/admin/x", nil), sess)
			r.Header.Set("X-CSRF-Token", "tok-123")
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			return r
		}, http.StatusForbidden},
		{"POST token in JSON body ignored", func() *http.Request {
			r := withSession(httptest.NewRequest(http.MethodPost, "http://vsf.test/admin/x", strings.NewReader("csrf_token=tok-123")), sess)
			r.Header.Set("Content-Type", "application/json")
			return r
		}, http.StatusForbidden},
	}

	for _, c := range cases {
		w := httptest.NewRecorder()
		mw.ServeHTTP(w, c.req())

		if w.Code != c.want {
			t.Errorf("%s: status %d, want %d", c.name, w.Code, c.want)
		}
	}
}

// requirePerm: thiếu quyền khi POST/HTMX -> 403 ngắn; có quyền -> đi tiếp; GET /admin/entries không được xem
// thì chuyển sang màn hình đầu tiên được phép.
func TestRequirePerm(t *testing.T) {
	h := &Handler{}
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mw := h.requirePerm(model.PermAPIKeys)(ok)

	run := func(r *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mw.ServeHTTP(w, r)

		return w
	}

	if w := run(httptest.NewRequest(http.MethodGet, "/admin/apikeys", nil)); w.Code != http.StatusForbidden {
		t.Errorf("no session: %d", w.Code)
	}

	if w := run(withSession(httptest.NewRequest(http.MethodGet, "/admin/apikeys", nil), &model.Session{Role: model.RoleAdmin})); w.Code != http.StatusOK {
		t.Errorf("admin: %d", w.Code)
	}

	viewer := &model.Session{Role: model.RoleViewer}
	if w := run(withSession(httptest.NewRequest(http.MethodPost, "/admin/apikeys", nil), viewer)); w.Code != http.StatusForbidden {
		t.Errorf("viewer POST: %d", w.Code)
	}

	r := withSession(httptest.NewRequest(http.MethodGet, "/admin/apikeys", nil), viewer)
	r.Header.Set("HX-Request", "true")

	if w := run(r); w.Code != http.StatusForbidden {
		t.Errorf("viewer HTMX: %d", w.Code)
	}

	// Trang đích sau đăng nhập: viewer không có quyền api keys nhưng có quyền khác -> 303 sang màn hình được phép.
	entries := h.requirePerm(model.PermAPIKeys)(ok)
	w := httptest.NewRecorder()
	entries.ServeHTTP(w, withSession(httptest.NewRequest(http.MethodGet, "/admin/entries", nil), viewer))

	if w.Code != http.StatusSeeOther || w.Header().Get("Location") == "" || w.Header().Get("Location") == "/admin/apikeys" {
		t.Errorf("landing redirect: %d Location=%q", w.Code, w.Header().Get("Location"))
	}
}

// requireSession: không cookie -> chuyển về trang đăng nhập (303, hoặc 401 + HX-Redirect với HTMX); đã có phiên
// trong context thì đi tiếp mà không tra DB.
func TestRequireSessionWithoutCookie(t *testing.T) {
	h := &Handler{cookieName: "vsf_session"}
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mw := h.requireSession(ok)

	w := httptest.NewRecorder()
	mw.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/entries", nil))

	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/admin/login" {
		t.Errorf("no cookie: %d %q", w.Code, w.Header().Get("Location"))
	}

	r := httptest.NewRequest(http.MethodGet, "/admin/entries", nil)
	r.Header.Set("HX-Request", "true")
	r.AddCookie(&http.Cookie{Name: "vsf_session", Value: ""})
	w = httptest.NewRecorder()
	mw.ServeHTTP(w, r)

	if w.Code != http.StatusUnauthorized || w.Header().Get("HX-Redirect") != "/admin/login" {
		t.Errorf("HTMX empty cookie: %d %q", w.Code, w.Header().Get("HX-Redirect"))
	}

	w = httptest.NewRecorder()
	mw.ServeHTTP(w, withSession(httptest.NewRequest(http.MethodGet, "/admin/entries", nil), &model.Session{Role: model.RoleViewer}))

	if w.Code != http.StatusOK {
		t.Errorf("session in context: %d", w.Code)
	}
}
