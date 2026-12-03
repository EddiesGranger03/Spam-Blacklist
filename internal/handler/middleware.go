package handler

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"vsf/internal/auth"
	"vsf/internal/inspector"
	"vsf/internal/lookalike"
	"vsf/internal/metrics"
	"vsf/internal/model"
	"vsf/internal/store"
)

type ctxKey int

const (
	sessKey ctxKey = iota
	apiKeyKey
)

const (
	sessionIdle     = 30 * time.Minute
	sessionAbsolute = 12 * time.Hour
)

// securityHeaders thêm các header bảo mật (CSP, nosniff, chống nhúng khung, HSTS khi bật HTTPS).
func (h *Handler) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; "+
				"frame-ancestors 'none'; form-action 'self'; base-uri 'none'")

		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Referrer-Policy", "same-origin")
		hd.Set("Cross-Origin-Opener-Policy", "same-origin")
		hd.Set("Cross-Origin-Resource-Policy", "same-origin")
		hd.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")

		if h.Cfg.CookieSecure {
			hd.Set("Strict-Transport-Security", "max-age=31536000")
		}

		if strings.HasPrefix(r.URL.Path, "/admin") {
			hd.Set("Cache-Control", "no-store")
		}

		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

// WriteHeader ghi nhận mã trạng thái lần đầu rồi chuyển tiếp cho writer gốc.
func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}

	w.ResponseWriter.WriteHeader(code)
}

// Write ghi nội dung và đặt mã 200 nếu chưa có mã trạng thái.
func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}

	return w.ResponseWriter.Write(b)
}

// Flush chuyển tiếp Flush cho writer gốc (dùng khi stream).
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap trả về writer gốc để http.ResponseController dùng được.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// instrument đo thời gian và ghi metric, Inspector và log cho mỗi request.
func (h *Handler) instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		path := r.URL.Path
		isInspectorInternal := strings.HasPrefix(path, "/admin/inspector") || strings.HasPrefix(path, "/static/") ||
			(!h.Cfg.InspectorAPI && strings.HasPrefix(path, "/v1/"))

		var bodySnippet string
		if !isInspectorInternal && strings.HasPrefix(path, "/admin") && r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) {
			b, _ := io.ReadAll(io.LimitReader(r.Body, 2048))
			r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(b), r.Body))
			bodySnippet = string(b)
		}

		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)

		if sw.status == 0 {
			sw.status = http.StatusOK
		}

		route := chi.RouteContext(r.Context()).RoutePattern()
		if route == "" {
			route = "unmatched"
		}

		dur := time.Since(start)
		metrics.HTTPDuration.WithLabelValues(r.Method, route, strconv.Itoa(sw.status)).Observe(dur.Seconds())

		if !isInspectorInternal && h.Inspector != nil {
			h.Inspector.Record(inspector.Record{
				Time:           start,
				Method:         r.Method,
				Path:           path,
				Query:          r.URL.RawQuery,
				FullPath:       r.URL.RequestURI(),
				Status:         sw.status,
				Duration:       dur,
				ClientIP:       h.clientIP(r),
				UserAgent:      r.UserAgent(),
				RequestHeaders: inspector.ExtractHeaders(r.Header),
				RequestBody:    inspector.RedactBody(path, bodySnippet),
				Route:          route,
				Screen:         inspector.ScreenOf(r),
			})
		}

		if route == "/healthz" || route == "/metrics" || (strings.HasPrefix(route, "/v1") && sw.status < 400) {
			return
		}

		if h.Log != nil {
			h.Log.Info("http", "method", r.Method, "route", route, "status", sw.status,
				"ms", dur.Milliseconds(), "ip", h.clientIP(r), "req_id", r.Context().Value(requestIDKey()))
		}
	})
}

// sessionFrom lấy phiên đăng nhập từ context của request (nil nếu không có).
func sessionFrom(r *http.Request) *model.Session {
	s, _ := r.Context().Value(sessKey).(*model.Session)
	return s
}

// redirectToLogin chuyển về trang đăng nhập (dùng HX-Redirect nếu là request HTMX).
func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", "/admin/login")
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
}

// requireSession là middleware yêu cầu có phiên đăng nhập hợp lệ.
func (h *Handler) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sess := sessionFrom(r); sess != nil {
			next.ServeHTTP(w, r)
			return
		}

		c, err := r.Cookie(h.cookieName)
		if err != nil || c.Value == "" {
			redirectToLogin(w, r)
			return
		}

		hash := auth.HashToken(c.Value)
		sess, err := h.Store.GetSession(r.Context(), hash)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				h.serverError(w, r, err)
				return
			}

			h.clearCookie(w)
			redirectToLogin(w, r)
			return
		}

		now := time.Now()
		if sess.Disabled || now.After(sess.ExpiresAt) || now.Sub(sess.LastSeenAt) > sessionIdle {
			_ = h.Store.DeleteSession(r.Context(), hash)
			h.clearCookie(w)
			redirectToLogin(w, r)
			return
		}

		if now.Sub(sess.LastSeenAt) > time.Minute {
			_ = h.Store.TouchSession(r.Context(), hash)
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessKey, &sess)))
	})
}

// requireRole trả về middleware yêu cầu vai trò tối thiểu min.
func requireRole(min model.Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s := sessionFrom(r)
			if s == nil || !s.Role.AtLeast(min) {
				http.Error(w, "Bạn không có quyền thực hiện thao tác này.", http.StatusForbidden)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// screens là các màn hình trên menu theo thứ tự, dùng để chọn trang thay thế khi không được xem trang Blacklist.
var screens = []struct{ perm, path string }{
	{model.PermEntriesView, "/admin/entries"}, {model.PermCheck, "/admin/check"}, {model.PermImport, "/admin/import"},
	{model.PermExport, "/admin/import"}, {model.PermAudit, "/admin/audit"}, {model.PermAIView, "/admin/ai"},
	{model.PermAPIKeys, "/admin/apikeys"},
}

// requirePerm trả về middleware yêu cầu có ít nhất một trong các quyền ids (đọc cùng phiên nên đổi quyền có hiệu lực ngay).
func (h *Handler) requirePerm(ids ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s := sessionFrom(r)
			if s != nil && slices.ContainsFunc(ids, func(id string) bool { return s.Role.Allowed(id, s.Perms) }) {
				next.ServeHTTP(w, r)
				return
			}

			if s == nil || r.Method != http.MethodGet || isHTMX(r) {
				http.Error(w, "Bạn không có quyền thực hiện thao tác này.", http.StatusForbidden)
				return
			}

			// /admin/entries là trang đích sau đăng nhập: người không được xem nó thì sang màn hình đầu tiên được phép.
			if r.URL.Path == "/admin/entries" {
				for _, sc := range screens {
					if s.Role.Allowed(sc.perm, s.Perms) {
						http.Redirect(w, r, sc.path, http.StatusSeeOther)
						return
					}
				}
			}

			// Trang đầy đủ (còn menu và nút đăng xuất) thay cho một dòng chữ trống.
			h.render(w, http.StatusForbidden, "denied", "layout", h.newPage(r, "Không có quyền", "", nil))
		})
	}
}

// sameOrigin kiểm tra Origin của request có cùng nguồn với server hay không (chống CSRF).
func sameOrigin(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		return err == nil && u.Host == r.Host
	}

	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" {
		return sfs == "same-origin" || sfs == "none"
	}

	return true
}

// csrfProtect là middleware kiểm tra token CSRF cho các request ghi.
func (h *Handler) csrfProtect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}

		s := sessionFrom(r)
		if s == nil || !sameOrigin(r) {
			http.Error(w, "Yêu cầu bị từ chối (origin).", http.StatusForbidden)
			return
		}

		tok := r.Header.Get("X-CSRF-Token")
		if tok == "" && strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			tok = r.PostFormValue("csrf_token")
		}

		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.CSRFToken)) != 1 {
			http.Error(w, "Yêu cầu bị từ chối (CSRF token).", http.StatusForbidden)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// clearCookie xóa cookie phiên trên trình duyệt.
func (h *Handler) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: h.cookieName, Value: "", Path: "/", MaxAge: -1, // #nosec G124 -- Secure theo COOKIE_SECURE; APP_ENV=production bắt buộc COOKIE_SECURE=true (config.validate)
		HttpOnly: true, Secure: h.Cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
}

var templateFuncs = template.FuncMap{
	"unicodeURL": lookalike.Unicode,
	"pageSizes":  func() []int { return pageSizes },
	"thousands": func(n int64) string { // 3996068 -> 3.996.068
		s := strconv.FormatInt(n, 10)
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "." + s[i:]
		}

		return s
	},
	"fmtTime": func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
	"fmtTimePtr": func(t *time.Time) string {
		if t == nil {
			return "—"
		}

		return t.Local().Format("2006-01-02 15:04")
	},
	"expired": func(t *time.Time) bool { return t != nil && t.Before(time.Now()) },
	"shorten": func(s string, n int) string {
		r := []rune(s)
		if len(r) <= n {
			return s
		}

		return string(r[:n]) + "…"
	},
	"deref": func(p *int64) int64 {
		if p == nil {
			return 0
		}

		return *p
	},
	"lower": strings.ToLower,
	"statusClass": func(status int) string {
		if status >= 200 && status < 300 {
			return "tag ok"
		}
		if status >= 400 && status < 500 {
			return "tag warn"
		}
		if status >= 500 {
			return "tag err"
		}
		return "tag"
	},
	"latencyClass": func(d time.Duration) string {
		if d < 10*time.Millisecond {
			return "latency-fast"
		}
		if d < 100*time.Millisecond {
			return "latency-med"
		}
		return "latency-slow"
	},
}
