package handler

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"vsf/internal/metrics"
	"vsf/internal/store"
	"vsf/internal/urlrisk"
)

// Hàng đợi URL cho bộ phận AI. GET /v1/ai/queue giao các URL (đã che tham số) mà bước sơ loại thấy đáng ngờ; kết quả
// gửi về qua POST /v1/ai/verdicts kèm queue_id. Hợp đồng API: README.md, mục "Hàng đợi URL cho bộ phận AI".

const (
	aiQueueDefaultLimit = 100
	aiQueueMaxLimit     = 500
	aiQueueDefaultLease = 15 * time.Minute
)

type aiQueueItem struct {
	QueueID   int64     `json:"queue_id"`
	URL       string    `json:"url"`
	Target    string    `json:"block_target"`
	MatchType string    `json:"block_match_type"`
	Level     string    `json:"level"`
	Score     float64   `json:"score"`
	Reasons   []string  `json:"reasons"`
	Hits      int64     `json:"hits"`
	FirstSeen time.Time `json:"first_seen_at"`
	LastSeen  time.Time `json:"last_seen_at"`
}

// reviewLevelName: level 0 là mẫu ngẫu nhiên không có dấu hiệu (để đo chỗ luật bỏ sót).
func reviewLevelName(level int) string {
	if level <= 0 {
		return "sample"
	}

	return urlrisk.Level(min(level, int(urlrisk.Dangerous))).String() // #nosec G115 -- 1..2
}

// apiAIQueue xử lý GET /v1/ai/queue?limit=N (scope ai_write). Mỗi lần gọi tính 1 đơn vị rate limit.
func (h *Handler) apiAIQueue(w http.ResponseWriter, r *http.Request) {
	limit := aiQueueDefaultLimit

	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > aiQueueMaxLimit {
			writeErr(w, http.StatusBadRequest, "limit must be between 1 and "+strconv.Itoa(aiQueueMaxLimit))
			return
		}

		limit = n
	}

	if !h.limited(w, r, 1) {
		return
	}

	lease := h.Cfg.URLReviewLease
	if lease <= 0 {
		lease = aiQueueDefaultLease
	}

	// Không dùng context của request: nếu client hủy giữa chừng, câu UPDATE vẫn có thể đã commit.
	ctx, cancel := writeCtx(r)
	defer cancel()

	rows, err := h.aiStore().ClaimReviews(ctx, limit, lease, apiKeyFrom(r).ID)
	if err != nil {
		h.Log.Error("ai queue", "key_id", apiKeyFrom(r).ID, "err", err)
		writeErr(w, http.StatusServiceUnavailable, "temporarily unavailable, retry later")

		return
	}

	items := make([]aiQueueItem, len(rows))
	for i, it := range rows {
		items[i] = aiQueueItem{QueueID: it.ID, URL: it.URL, Target: it.Target, MatchType: it.MatchType,
			Level: reviewLevelName(it.Level), Score: it.Score, Reasons: it.Reasons, Hits: it.Hits,
			FirstSeen: it.FirstSeen, LastSeen: it.LastSeen}
	}

	metrics.URLReview.WithLabelValues("pulled").Add(float64(len(items)))
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "lease_seconds": int(lease.Seconds())})
}

// resolveReviews điền các mục trả lời một dòng hàng đợi: URL và match_type lấy từ dòng đó (URL AI nhìn thấy đã bị che
// nên không dùng để chặn được). Domain tin cậy hoặc dịch vụ dùng chung không bị AI chặn tự động.
func (h *Handler) resolveReviews(ctx context.Context, items []aiVerdictItem) error {
	var ids []int64

	for _, it := range items {
		if it.QueueID > 0 {
			ids = append(ids, it.QueueID)
		}
	}

	rows, err := h.aiStore().ReviewsByID(ctx, ids)
	if err != nil {
		return err
	}

	for i := range items {
		it := &items[i]
		if it.QueueID == 0 {
			continue
		}

		row, ok := rows[it.QueueID]
		if !ok {
			it.reject = "unknown or expired queue_id"
			continue
		}

		it.URL, it.MatchType = row.Target, row.MatchType
		it.needsAdmin = h.blockNeedsAdmin(row)
	}

	return nil
}

// blockNeedsAdmin: chặn mục này có thể chặn nhầm cả một dịch vụ đang được nhiều người dùng.
func (h *Handler) blockNeedsAdmin(row store.ReviewItem) bool {
	host, _, path, _ := urlrisk.SplitNormalized(row.Target)

	// Trang gốc (hoặc cả domain) của một dịch vụ dùng chung không phải nội dung của một người đăng: để admin quyết.
	if path == "" && urlrisk.SharedHost(host) {
		return true
	}

	return h.TrustedHost != nil && !urlrisk.UserContent(host) && h.TrustedHost(host)
}

// completeReviews đánh dấu các dòng hàng đợi đã được trả lời. Lỗi chỉ ghi log: kết quả đã được áp dụng, dòng sẽ được
// giao lại sau lease và gửi lại kết quả là idempotent.
func (h *Handler) completeReviews(r *http.Request, items []aiVerdictItem, results []aiVerdictResult) {
	done := map[int64]string{}

	for i, it := range items {
		if it.QueueID == 0 {
			continue
		}

		results[i].QueueID = it.QueueID

		switch results[i].Status {
		case aiResultCreated, aiResultUpdated, aiResultSkipped:
			done[it.QueueID] = it.Verdict
		}
	}

	if len(done) == 0 {
		return
	}

	ctx, cancel := writeCtx(r)
	defer cancel()

	if err := h.aiStore().CompleteReviews(ctx, done); err != nil {
		h.Log.Error("ai queue complete", "count", len(done), "err", err)
		return
	}

	metrics.URLReview.WithLabelValues("done").Add(float64(len(done)))
}
