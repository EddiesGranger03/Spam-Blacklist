package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	chimw "github.com/go-chi/chi/v5/middleware"

	"vsf/internal/apikey"
	"vsf/internal/checker"
	"vsf/internal/metrics"
	"vsf/internal/model"
	"vsf/internal/normalize"
)

// requestIDKey trả về khóa context dùng để lưu request ID.
func requestIDKey() any { return chimw.RequestIDKey }

// apiKeyFrom lấy API key đã xác thực từ context của request.
func apiKeyFrom(r *http.Request) *model.APIKey {
	k, _ := r.Context().Value(apiKeyKey).(*model.APIKey)
	return k
}

// apiAuth là middleware kiểm tra header X-API-Key; từ chối nếu thiếu hoặc sai key.
func (h *Handler) apiAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Cfg.AuthDisabled {
			anon := &model.APIKey{ID: 0, Name: "dev-anonymous", RPSLimit: 1_000_000, Scopes: model.Scopes}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), apiKeyKey, anon)))
			return
		}

		raw := r.Header.Get("X-API-Key")
		if raw == "" {
			if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
				raw = strings.TrimPrefix(a, "Bearer ")
			}
		}

		k, err := h.APIKeys.Authenticate(r.Context(), raw, h.clientIP(r))
		if err != nil {
			switch {
			case errors.Is(err, apikey.ErrMissing), errors.Is(err, apikey.ErrInvalid):
				metrics.APIKeyRequests.WithLabelValues("none", "unauthorized").Inc()
				w.Header().Set("WWW-Authenticate", `ApiKey realm="vsf"`)
				writeErr(w, http.StatusUnauthorized, err.Error())

			case errors.Is(err, apikey.ErrTooManyAuthAttempts):
				// Cache-miss (prefix mới/lạ) từ IP này đã vượt giới hạn tra DB. Không lộ chi tiết
				// "DB" ra ngoài; với client gửi đúng 1 key thật thì nhánh này gần như không bao giờ
				// chạm tới vì key đã nằm trong cache. Xem docs/ATTACK_PUBLIC_API.md, finding A1.
				metrics.APIKeyRequests.WithLabelValues("none", "auth_rate_limited").Inc()
				w.Header().Set("Retry-After", "1")
				writeErr(w, http.StatusTooManyRequests, err.Error())

			case errors.Is(err, apikey.ErrRevoked):
				metrics.APIKeyRequests.WithLabelValues("none", "revoked").Inc()
				writeErr(w, http.StatusForbidden, err.Error())

			case errors.Is(err, apikey.ErrExpired):
				metrics.APIKeyRequests.WithLabelValues("none", "expired").Inc()
				writeErr(w, http.StatusForbidden, err.Error())

			default:
				h.Log.Error("api key lookup", "err", err)
				writeErr(w, http.StatusServiceUnavailable, "authentication temporarily unavailable")
			}

			return
		}

		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), apiKeyKey, k)))
	})
}

// requireScope chỉ cho key có scope đi tiếp; ngược lại 403. Chạy sau apiAuth (key đã nằm trong context, scope đọc từ
// cache key trong bộ nhớ): không thêm truy vấn hay cấp phát nào cho đường check.
func requireScope(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			k := apiKeyFrom(r)
			if k == nil || !k.HasScope(scope) {
				id := "none"
				if k != nil {
					id = strconv.FormatInt(k.ID, 10)
				}

				metrics.APIKeyRequests.WithLabelValues(id, "forbidden_scope").Inc()
				writeErr(w, http.StatusForbidden, "api key does not have scope "+scope)

				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// limited kiểm tra giới hạn tốc độ của key cho số mục của request; trả false và ghi 429 nếu vượt.
func (h *Handler) limited(w http.ResponseWriter, r *http.Request, units int) bool {
	k := apiKeyFrom(r)
	id := strconv.FormatInt(k.ID, 10)

	if err := h.APIKeys.Allow(r.Context(), k, units); err != nil {
		switch {
		case errors.Is(err, apikey.ErrRateLimited):
			metrics.APIKeyRequests.WithLabelValues(id, "rate_limited").Inc()
			w.Header().Set("Retry-After", "1")
			writeErr(w, http.StatusTooManyRequests, "rate limit exceeded")

		case errors.Is(err, apikey.ErrQuotaExceeded):
			metrics.APIKeyRequests.WithLabelValues(id, "quota_exceeded").Inc()
			w.Header().Set("Retry-After", "3600")
			writeErr(w, http.StatusTooManyRequests, "daily quota exceeded")

		default:
			h.Log.Error("rate limit", "err", err)
			writeErr(w, http.StatusInternalServerError, "internal error")
		}

		return false
	}

	metrics.APIKeyRequests.WithLabelValues(id, "ok").Inc()
	return true
}

// apiCheckOne xử lý GET /v1/check: kiểm tra một giá trị.
func (h *Handler) apiCheckOne(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	cost := itemCost(q.Get("type"), q.Get("value"))
	metrics.APIItems.WithLabelValues("check").Inc()
	metrics.APICostUnits.WithLabelValues("check").Add(float64(cost))

	if !h.limited(w, r, min(cost, h.keyBurst(apiKeyFrom(r)))) {
		return
	}

	res, err := h.Checker.CheckRegion(r.Context(), normalize.Type(q.Get("type")), q.Get("value"), q.Get("region"))
	if err != nil {
		if errors.Is(err, checker.ErrInvalidInput) {
			writeErr(w, http.StatusBadRequest, err.Error())
			h.recordCheck(r, "check", q.Get("type"), res, "invalid")

			return
		}

		h.Log.Error("check failed", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}

	writeJSON(w, http.StatusOK, res)
	h.recordCheck(r, "check", q.Get("type"), res, "")
}

// apiCheckBatch xử lý POST /v1/check/batch: kiểm tra nhiều mục trong một request.
func (h *Handler) apiCheckBatch(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req struct {
		Items  []checker.Item `json:"items"`
		Region string         `json:"region"` // mặc định cho các mục không tự khai báo region
	}

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(&req); err != nil {
		// U7: body vượt 1 MiB là lỗi kích thước (413), không phải JSON sai (400); giống apiAIVerdicts.
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, http.StatusRequestEntityTooLarge, "request body larger than "+strconv.Itoa(1<<20)+" bytes")
			return
		}

		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	if len(req.Items) == 0 || len(req.Items) > checker.MaxBatch {
		writeErr(w, http.StatusBadRequest, "items must contain 1 to "+strconv.Itoa(checker.MaxBatch)+" entries")
		return
	}

	cost := 0
	for _, it := range req.Items {
		cost += itemCost(it.Type, it.Value)
	}

	metrics.APIItems.WithLabelValues("batch").Add(float64(len(req.Items)))
	metrics.APICostUnits.WithLabelValues("batch").Add(float64(cost))

	// Một lô đắt hơn cỡ xô token của key sẽ bị 429 mãi mãi; kẹp ở cỡ xô (lô đó tiêu hết xô, lô sau phải chờ nạp lại).
	if !h.limited(w, r, min(cost, h.keyBurst(apiKeyFrom(r)))) {
		return
	}

	for i := range req.Items {
		if req.Items[i].Region == "" {
			req.Items[i].Region = req.Region
		}
	}

	results := h.Checker.CheckBatch(r.Context(), req.Items)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})

	if h.RequestLog != nil {
		for i := range results {
			bad := ""
			if results[i].Error != "" {
				bad = "invalid"
			}

			h.recordCheck(r, "batch", req.Items[i].Type, results[i].Result, bad)
		}
	}
}

// U5 (docs/SCALE_TEST.md 6.6): rate limit/quota trừ theo CHI PHÍ của mục, không theo số mục. URL nhiều tầng path,
// nhiều label host hoặc dài tốn CPU gấp 8–16 lần URL ngắn (đo: batch 100 URL ngắn 223k mục/s; 12–20 tầng 29k;
// ~1,8 KB 23k; ~1.000 tầng 14k), nên key có rps_limit=R trước đây đốt được CPU gấp ~16 lần R URL ngắn.
//
//	cost = 1 + max(0, tầng_path − 4)/2 + max(0, label_host − 4)/2 + max(0, độ_dài − 256)/256   (chia nguyên, trần 16)
//
// SĐT, giá trị không phải URL và URL thường (≤ 4 tầng path, ≤ 4 label host, ≤ 256 byte) luôn tốn 1 như trước.
// Tính trên chuỗi thô, O(độ dài), TRƯỚC khi chuẩn hóa: kẻ tấn công không đốt CPU chuẩn hóa được trước khi bị trừ.
// Đếm cả "\" và "%2f" như dấu "/" vì bộ chuẩn hóa cũng coi chúng là ranh giới (thừa thì chỉ tính đắt hơn).
const (
	costFreeSegments = 4
	costFreeLabels   = 4
	costFreeBytes    = 256
	maxItemCost      = 16
)

// itemCost trả số đơn vị rate limit của một mục (xem công thức ở trên).
func itemCost(typ, value string) int {
	if normalize.Type(typ) != normalize.TypeURL {
		return 1
	}

	rest := value
	if i := strings.Index(rest, "://"); i >= 0 && i < 16 {
		rest = rest[i+3:]
	}

	hostEnd := strings.IndexAny(rest, `/\?#`)
	if hostEnd < 0 {
		hostEnd = len(rest)
	}

	host, path := rest[:hostEnd], rest[hostEnd:]
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}

	labels := strings.Count(host, ".") + 1
	segments := 0

	for i := 0; i < len(path); i++ {
		sep := isPathSep(path[i])
		if !sep && path[i] == '%' && i+2 < len(path) && path[i+1] == '2' && (path[i+2] == 'f' || path[i+2] == 'F') {
			sep, i = true, i+2
		}

		if sep && i+1 < len(path) && !isPathSep(path[i+1]) {
			segments++
		}
	}

	cost := 1 + max(0, segments-costFreeSegments)/2 + max(0, labels-costFreeLabels)/2 + max(0, len(value)-costFreeBytes)/costFreeBytes

	return min(cost, maxItemCost)
}

// isPathSep: "/" hoặc dấu gạch ngược (trình duyệt và bộ chuẩn hóa coi như "/").
func isPathSep(b byte) bool { return b == '/' || b == 0x5c }

// keyBurst là cỡ xô token của key (như apikey.Service.Allow: max(rps_limit hoặc RATE_LIMIT_RPS, max_batch)). Một lần
// gọi tốn nhiều hơn cỡ xô sẽ không bao giờ qua, nên chi phí được kẹp ở đây.
func (h *Handler) keyBurst(k *model.APIKey) int {
	rps := k.RPSLimit
	if rps <= 0 {
		rps = h.Cfg.RateLimitRPS
	}

	if rps <= 0 {
		return maxItemCost * checker.MaxBatch // Config dựng tay (test) không có RATE_LIMIT_RPS: không kẹp
	}

	return max(rps, k.MaxBatch)
}
