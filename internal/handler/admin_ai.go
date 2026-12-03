package handler

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"vsf/internal/model"
	"vsf/internal/store"
)

// Trang /admin/ai (editor trở lên): admin kiểm soát những gì service AI ghi vào blacklist. Mỗi nút dùng đúng hàm store
// của form entry (DeleteEntry / UpdateEntry -> change_log + audit + Pub/Sub), rồi đánh dấu thông báo đã xử lý (có audit).

const aiBadgeCap = 999

type aiPageData struct {
	Items   []model.AINotification
	All     bool
	NextURL string
}

// aiOpenBadge trả số thông báo AI chưa xử lý cho menu ("" khi 0 hoặc lỗi: menu không được làm hỏng trang).
func (h *Handler) aiOpenBadge(r *http.Request) string {
	ctx, cancel := context.WithTimeout(r.Context(), 500*time.Millisecond)
	defer cancel()

	n, err := h.Store.CountOpenAINotifications(ctx, aiBadgeCap+1)
	if err != nil || n == 0 {
		return ""
	}

	if n > aiBadgeCap {
		return strconv.Itoa(aiBadgeCap) + "+"
	}

	return strconv.Itoa(n)
}

// aiPage liệt kê thông báo AI (mặc định chỉ mục chưa xử lý; ?all=1 = tất cả).
func (h *Handler) aiPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	all := q.Get("all") == "1"
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)

	items, next, err := h.Store.ListAINotifications(r.Context(), store.AINotificationFilter{OpenOnly: !all, Cursor: before, Limit: 50})
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	d := aiPageData{Items: items, All: all}

	if next > 0 {
		v := url.Values{"before": {strconv.FormatInt(next, 10)}}
		if all {
			v.Set("all", "1")
		}

		d.NextURL = "/admin/ai?" + v.Encode()
	}

	h.render(w, http.StatusOK, "ai", "layout", h.newPage(r, "AI", "ai", d))
}

// aiNotificationFrom đọc thông báo theo {id}; ghi 404 và trả false nếu không có.
func (h *Handler) aiNotificationFrom(w http.ResponseWriter, r *http.Request) (model.AINotification, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return model.AINotification{}, false
	}

	n, err := h.Store.GetAINotification(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return n, false
	} else if err != nil {
		h.serverError(w, r, err)
		return n, false
	}

	return n, true
}

// finishAI đánh dấu thông báo đã xử lý và chuyển về trang AI.
func (h *Handler) finishAI(w http.ResponseWriter, r *http.Request, id int64, resolution, flash string) {
	ctx, cancel := writeCtx(r)
	defer cancel()

	err := h.Store.AckAINotification(ctx, id, resolution, h.actorFrom(r))
	if errors.Is(err, store.ErrAlreadyHandled) && resolution != store.AIResolutionAck {
		// Đã có người xác nhận trước, nhưng thao tác trên entry vừa xong vẫn có hiệu lực (và đã có audit entry.*).
		err = nil
	}

	switch {
	case errors.Is(err, store.ErrAlreadyHandled):
		http.Error(w, "Thông báo này đã được xử lý.", http.StatusConflict)
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	case err != nil:
		h.serverError(w, r, err)
	default:
		http.Redirect(w, r, "/admin/ai?flash="+flash, http.StatusSeeOther)
	}
}

// aiAck: admin đã xem, giữ nguyên entry.
func (h *Handler) aiAck(w http.ResponseWriter, r *http.Request) {
	n, ok := h.aiNotificationFrom(w, r)
	if !ok {
		return
	}

	h.finishAI(w, r, n.ID, store.AIResolutionAck, "ai_ack")
}

// aiRemove gỡ entry liên quan (store.DeleteEntry: change_log + audit + Pub/Sub). AI sẽ không thêm lại khóa này.
func (h *Handler) aiRemove(w http.ResponseWriter, r *http.Request) {
	n, ok := h.aiNotificationFrom(w, r)
	if !ok {
		return
	}

	if n.EntryID == nil {
		http.Error(w, "Thông báo này không gắn với entry nào.", http.StatusBadRequest)
		return
	}

	ctx, cancel := writeCtx(r)
	defer cancel()

	if err := h.Store.DeleteEntry(ctx, *n.EntryID, h.actorFrom(r)); err != nil && !errors.Is(err, store.ErrNotFound) {
		h.serverError(w, r, err)
		return
	}

	h.afterWrite(r)
	h.finishAI(w, r, n.ID, store.AIResolutionRemoved, "ai_removed")
}

// aiWhitelist chuyển entry liên quan sang WHITELIST (store.UpdateEntry). Category/risk về none/0 theo luật chung của
// store cho WHITELIST, các trường khác giữ nguyên. Từ đó entry là của admin: AI không sửa được nữa.
func (h *Handler) aiWhitelist(w http.ResponseWriter, r *http.Request) {
	n, ok := h.aiNotificationFrom(w, r)
	if !ok {
		return
	}

	if n.EntryID == nil {
		http.Error(w, "Thông báo này không gắn với entry nào.", http.StatusBadRequest)
		return
	}

	ctx, cancel := writeCtx(r)
	defer cancel()

	e, err := h.Store.GetEntry(ctx, *n.EntryID)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Entry không còn tồn tại.", http.StatusNotFound)
		return
	} else if err != nil {
		h.serverError(w, r, err)
		return
	}

	if e.Status != model.StatusWhitelist {
		in := model.EntryInput{Status: model.StatusWhitelist, Category: model.CategoryNone, Source: e.Source, Note: e.Note, ExpiresAt: e.ExpiresAt}
		if _, err := h.Store.UpdateEntry(ctx, e.ID, in, h.actorFrom(r)); err != nil {
			h.serverError(w, r, err)
			return
		}

		h.afterWrite(r)
	}

	h.finishAI(w, r, n.ID, store.AIResolutionWhitelist, "ai_whitelisted")
}
