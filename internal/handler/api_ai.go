package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"vsf/internal/metrics"
	"vsf/internal/model"
	"vsf/internal/normalize"
	"vsf/internal/store"
)

// POST /v1/ai/verdicts: một service AI (team khác) ghi kết quả đánh giá URL vào CÙNG blacklist. Hợp đồng API đầy đủ:
// README.md, mục "API cho service AI". Tóm tắt ngữ nghĩa:
//   - chỉ key có scope ai_write; rate limit + quota như key thường (mỗi mục = 1 đơn vị);
//   - verdict độc hại (scam/phishing/malware/spam) -> tạo entry BLACKLIST, hoặc cập nhật entry do chính AI tạo mà từ đó
//     chưa ai sửa (store.AIKeyStates.AIOwned);
//   - ADMIN THẮNG AI: entry do admin tạo/sửa không bao giờ bị AI ghi đè (chỉ để lại thông báo nếu AI đề xuất khác),
//     entry WHITELIST không bao giờ bị lật thành BLACKLIST, entry AI đã bị gỡ không được thêm lại;
//   - verdict safe không xóa gì; suspicious không chặn, chỉ báo admin;
//   - idempotent theo (match_type, value) và external_id: gửi lại cùng lô không đổi gì.
//
// Mọi lần ghi đi qua store.CreateEntry/UpdateEntryIfUnchanged (change_log + audit + Pub/Sub), nên filter của mọi pod
// tự đồng bộ như khi admin thêm entry. Đường check không đổi gì (không thêm truy vấn hay khóa).

// verdict -> category của entry khi ghi (verdict độc hại). Các verdict khác: safe, suspicious.
var aiMaliciousVerdicts = map[string]string{"scam": "scam", "phishing": "phishing", "malware": "malware", "spam": "spam"}

const (
	aiVerdictSafe       = "safe"
	aiVerdictSuspicious = "suspicious"

	aiMaxReasonBytes     = 1000
	aiMaxModelBytes      = 100
	aiMaxExternalIDBytes = 128
)

// Kết quả từng mục.
const (
	aiResultCreated = "created"
	aiResultUpdated = "updated"
	aiResultSkipped = "skipped"
	aiResultInvalid = "invalid"
	aiResultError   = "error" // lỗi tạm thời phía server: gửi lại mục này (idempotent)
	aiResultRetry   = "retry" // chưa xử lý (hết ngân sách thời gian của lô hoặc client hủy): chưa ghi gì, gửi lại mục này
)

// Thời gian: mỗi mục có deadline riêng aiItemTimeout; cả lô chỉ BẮT ĐẦU mục mới trong aiBatchBudget (biến để test chỉnh).
var (
	aiItemTimeout = writeTimeout
	aiBatchBudget = 40 * time.Second
)

// aiStopReason: lý do không bắt đầu thêm mục nào ("" = được tiếp tục).
func aiStopReason(ctx context.Context, budget time.Time) string {
	switch {
	case ctx.Err() != nil:
		return "request_canceled (not processed; resend this item)"
	case time.Now().After(budget):
		return "batch_time_budget_exceeded (not processed; resend this item)"
	}

	return ""
}

type aiVerdictItem struct {
	URL        string   `json:"url"`
	MatchType  string   `json:"match_type"`
	Verdict    string   `json:"verdict"`
	Confidence *float64 `json:"confidence"`
	Reason     string   `json:"reason"`
	Model      string   `json:"model"`
	ExternalID string   `json:"external_id"`
	// QueueID: kết quả cho một dòng của GET /v1/ai/queue; khi đó url/match_type lấy từ dòng đó.
	QueueID int64 `json:"queue_id"`

	reject     string // lý do từ chối đã biết trước khi chuẩn hóa
	needsAdmin bool   // verdict độc hại chỉ được báo admin, không tự chặn (resolveReviews)
}

type aiVerdictResult struct {
	Index      int    `json:"index"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	EntryID    *int64 `json:"entry_id,omitempty"`
	MatchType  string `json:"match_type,omitempty"`
	Value      string `json:"value,omitempty"`
	ExternalID string `json:"external_id,omitempty"`
	QueueID    int64  `json:"queue_id,omitempty"`
}

// aiPrepared là một mục đã kiểm tra và chuẩn hóa, sẵn sàng quyết định.
type aiPrepared struct {
	idx        int
	key        normalize.Key
	verdict    string
	category   string // "" nếu verdict không độc hại
	risk       int
	confidence float64
	reason     string
	model      string
	externalID string
}

// aiBatchLimit là số mục tối đa một lần gọi của key k: không quá AI_MAX_BATCH, và không quá cỡ xô token của key
// (max(rps_limit, max_batch), xem apikey.Service.Allow), vì lô lớn hơn xô sẽ bị 429 mãi mãi.
func (h *Handler) aiBatchLimit(k *model.APIKey) int {
	maxBatch, _, _ := h.Cfg.AILimits()

	rps := k.RPSLimit
	if rps <= 0 {
		rps = h.Cfg.RateLimitRPS
	}

	if rps <= 0 { // Config dựng tay (test) không có RATE_LIMIT_RPS
		rps = maxBatch
	}

	return min(maxBatch, max(rps, k.MaxBatch))
}

// aiStore là Store mà đường AI dùng: pool riêng nếu có (U3), không thì Store chung.
func (h *Handler) aiStore() *store.Store {
	if h.AIStore != nil {
		return h.AIStore
	}

	return h.Store
}

// apiAIVerdicts xử lý POST /v1/ai/verdicts.
func (h *Handler) apiAIVerdicts(w http.ResponseWriter, r *http.Request) {
	k := apiKeyFrom(r)
	_, maxBody, _ := h.Cfg.AILimits()
	r.Body = http.MaxBytesReader(w, r.Body, int64(maxBody))

	var req struct {
		Items []aiVerdictItem `json:"items"`
	}

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, http.StatusRequestEntityTooLarge, "request body larger than "+strconv.Itoa(maxBody)+" bytes")
			return
		}

		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())

		return
	}

	limit := h.aiBatchLimit(k)
	if len(req.Items) == 0 || len(req.Items) > limit {
		writeErr(w, http.StatusBadRequest, "items must contain 1 to "+strconv.Itoa(limit)+" entries for this api key")
		return
	}

	if !h.limited(w, r, len(req.Items)) {
		return
	}

	lookup, cancelLookup := writeCtx(r)
	err := h.resolveReviews(lookup, req.Items)

	cancelLookup()

	var results []aiVerdictResult

	if err == nil {
		results, err = h.processAIVerdicts(r.Context(), h.clientIP(r), k, req.Items)
	}

	if err != nil {
		h.Log.Error("ai verdicts", "key_id", k.ID, "err", err)
		writeErr(w, http.StatusServiceUnavailable, "temporarily unavailable, retry the batch (it is idempotent)")

		return
	}

	h.completeReviews(r, req.Items, results)

	summary := map[string]int{}

	for _, res := range results {
		summary[res.Status]++
		metrics.AIVerdicts.WithLabelValues(res.Status).Inc()
	}

	writeJSON(w, http.StatusOK, map[string]any{"results": results, "summary": summary})
}

// prepareAIItem kiểm tra và chuẩn hóa một mục; trả lý do nếu không hợp lệ.
func (h *Handler) prepareAIItem(i int, it aiVerdictItem) (aiPrepared, string) {
	p := aiPrepared{idx: i, verdict: strings.ToLower(strings.TrimSpace(it.Verdict)),
		reason: strings.TrimSpace(it.Reason), model: strings.TrimSpace(it.Model), externalID: strings.TrimSpace(it.ExternalID)}

	switch {
	case it.reject != "":
		return p, it.reject
	case it.Confidence == nil:
		return p, "confidence is required (0..1)"
	case *it.Confidence < 0 || *it.Confidence > 1 || math.IsNaN(*it.Confidence):
		return p, "confidence must be between 0 and 1"
	case len(p.reason) > aiMaxReasonBytes || !utf8.ValidString(p.reason):
		return p, fmt.Sprintf("reason must be valid UTF-8, at most %d bytes", aiMaxReasonBytes)
	case len(p.model) > aiMaxModelBytes || !utf8.ValidString(p.model):
		return p, fmt.Sprintf("model must be valid UTF-8, at most %d bytes", aiMaxModelBytes)
	case len(p.externalID) > aiMaxExternalIDBytes || !printableASCII(p.externalID):
		return p, fmt.Sprintf("external_id must be printable ASCII, at most %d bytes", aiMaxExternalIDBytes)
	}

	p.confidence = *it.Confidence
	p.risk = int(math.Round(p.confidence * 100))

	cat, malicious := aiMaliciousVerdicts[p.verdict]

	switch {
	case malicious && it.needsAdmin:
		// Đi theo đường "suspicious": không chặn, admin được báo kèm kết luận thật của AI.
		p.reason = strings.ToValidUTF8(truncate("[trusted or shared host, not auto-blocked; AI verdict: "+p.verdict+"] "+p.reason,
			aiMaxReasonBytes), "")
		p.verdict = aiVerdictSuspicious
	case malicious:
		p.category = cat
	case p.verdict != aiVerdictSafe && p.verdict != aiVerdictSuspicious:
		return p, `verdict must be one of "scam", "phishing", "malware", "spam", "suspicious", "safe"`
	}

	// match_type mặc định theo đúng luật của form admin (Task 1): có query -> exact, có path/port -> prefix, chỉ host
	// -> domain. Không bao giờ cắt path để chặn cả domain sạch.
	mt := normalize.MatchType(strings.ToLower(strings.TrimSpace(it.MatchType)))
	if mt == "" {
		if m, _ := suggestURLMatchType(it.URL); m != "" {
			mt = m
		} else {
			mt = normalize.MatchDomain
		}
	}

	key, err := normalize.NormalizeEntry(normalize.TypeURL, mt, it.URL, h.Cfg.DefaultRegion)
	if err != nil {
		return p, userMessage(err)
	}

	p.key = key

	return p, ""
}

// printableASCII: external_id hiện trên trang admin và trong log, không nhận ký tự điều khiển.
func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}

	return true
}

// processAIVerdicts chuẩn hóa, quyết định và ghi cả lô. Lỗi trả về (chỉ ở bước tra cứu chung) nghĩa là chưa ghi gì.
// Dùng chung cho POST /v1/ai/verdicts và consumer Kafka (ip = nguồn ghi vào audit).
func (h *Handler) processAIVerdicts(rctx context.Context, ip string, k *model.APIKey, items []aiVerdictItem) ([]aiVerdictResult, error) {
	results := make([]aiVerdictResult, len(items))
	prepared := make([]aiPrepared, 0, len(items))
	seen := make(map[string]int, len(items))

	var extIDs []string

	for i, it := range items {
		results[i] = aiVerdictResult{Index: i, ExternalID: strings.TrimSpace(it.ExternalID)}

		p, bad := h.prepareAIItem(i, it)
		if bad != "" {
			results[i].Status, results[i].Reason = aiResultInvalid, bad
			continue
		}

		results[i].MatchType, results[i].Value = string(p.key.MatchType), p.key.Value

		// Cùng khóa xuất hiện nhiều lần trong một lô: chỉ mục đầu được xử lý, để các lần ghi song song không đụng nhau.
		ident := string(p.key.MatchType) + "|" + p.key.Value
		if first, dup := seen[ident]; dup {
			results[i].Status, results[i].Reason = aiResultSkipped, "duplicate_in_batch (same key as item "+strconv.Itoa(first)+")"
			continue
		}

		seen[ident] = i
		prepared = append(prepared, p)

		if p.externalID != "" {
			extIDs = append(extIDs, p.externalID)
		}
	}

	if len(prepared) == 0 {
		return results, nil
	}

	ctx, cancel := detachedWriteCtx(rctx)
	defer cancel()

	prior, err := h.aiStore().AIExternalIDs(ctx, k.ID, extIDs)
	if err != nil {
		return nil, err
	}

	todo := prepared[:0]

	for _, p := range prepared {
		if pr, ok := prior[p.externalID]; ok && p.externalID != "" {
			results[p.idx].Status, results[p.idx].Reason = aiResultSkipped, "duplicate_external_id (previous action: "+pr.Action+")"
			results[p.idx].EntryID = pr.EntryID

			continue
		}

		todo = append(todo, p)
	}

	keys := make([]normalize.Key, len(todo))
	for i, p := range todo {
		keys[i] = p.key
	}

	states, err := h.aiStore().AIKeyStates(ctx, keys)
	if err != nil {
		return nil, err
	}

	_, _, workers := h.Cfg.AILimits()
	actor := model.Actor{Email: "ai:" + k.Name, IP: ip}

	var (
		mu     sync.Mutex
		notifs []store.NewAINotification
		wrote  bool
		wg     sync.WaitGroup
		sem    = make(chan struct{}, workers)
	)

	// Deadline theo TỪNG mục (aiItemTimeout) thay vì một deadline writeTimeout cho cả lô: trên Postgres có fsync thật
	// (~10 ms/commit) lô 1000 mục mất > 10 s và các mục cuối từng hết hạn giữa chừng thành "error". Cả lô bị chặn bởi
	// ngân sách aiBatchBudget (< WriteTimeout 60 s của server để response vẫn kịp gửi): mục CHƯA BẮT ĐẦU khi hết ngân
	// sách hoặc client đã hủy trả status "retry" (chưa ghi gì, gửi lại an toàn); mục đã bắt đầu chạy tới hết deadline riêng.
	budget := time.Now().Add(aiBatchBudget)

	for i, p := range todo {
		sem <- struct{}{}

		if reason := aiStopReason(rctx, budget); reason != "" {
			<-sem
			results[p.idx].Status, results[p.idx].Reason = aiResultRetry, reason

			continue
		}

		wg.Add(1)

		go func(p aiPrepared, st store.AIKeyState) {
			defer func() { <-sem; wg.Done() }()

			ictx, icancel := context.WithTimeout(context.WithoutCancel(rctx), aiItemTimeout)
			defer icancel()

			res, n, w := h.decideAIVerdict(ictx, k, actor, p, st, true)
			res.Index, res.MatchType, res.Value, res.ExternalID = p.idx, string(p.key.MatchType), p.key.Value, p.externalID
			results[p.idx] = res

			mu.Lock()
			if n != nil {
				notifs = append(notifs, *n)
			}
			wrote = wrote || w
			mu.Unlock()
		}(p, states[i])
	}

	wg.Wait()

	// Phần kết thúc (thông báo admin, đồng bộ filter) có deadline riêng: ctx của bước tra cứu có thể đã gần hết hạn.
	cancel()
	ctx, cancel = detachedWriteCtx(rctx)
	defer cancel()

	if err := h.aiStore().AddAINotifications(ctx, notifs); err != nil {
		// Entry đã ghi vẫn đúng (filter đã đồng bộ qua change_log); chỉ mất thông báo: ghi log để vận hành biết.
		h.Log.Error("ai notifications", "key_id", k.ID, "count", len(notifs), "err", err)
	}

	if wrote {
		// Đồng bộ filter của pod này ngay (pod khác nhận qua Pub/Sub), như afterWrite của form admin.
		if err := h.Feed.SyncNow(ctx); err != nil {
			h.Log.Error("sync after ai write", "err", err)
		}
	}

	return results, nil
}

// decideAIVerdict áp luật "admin thắng AI" cho một mục và ghi nếu được phép. Trả kết quả, thông báo cần ghi (nil = không)
// và wrote = đã ghi entry. retry: được phép đọc lại trạng thái một lần khi CreateEntry gặp trùng (lô khác/admin vừa tạo).
func (h *Handler) decideAIVerdict(ctx context.Context, k *model.APIKey, actor model.Actor, p aiPrepared, st store.AIKeyState,
	retry bool) (aiVerdictResult, *store.NewAINotification, bool) {
	notify := func(action string, e *model.Entry) *store.NewAINotification {
		n := &store.NewAINotification{APIKeyID: k.ID, KeyName: k.Name, Key: p.key, Verdict: p.verdict, Confidence: p.confidence,
			Reason: p.reason, Model: p.model, ExternalID: p.externalID, Action: action}
		if e != nil {
			id := e.ID
			n.EntryID = &id
		}

		return n
	}

	skip := func(reason string, e *model.Entry) aiVerdictResult {
		res := aiVerdictResult{Status: aiResultSkipped, Reason: reason}
		if e != nil {
			id := e.ID
			res.EntryID = &id
		}

		return res
	}

	e := st.Entry

	switch {
	case st.Removed:
		// AI đã từng thêm khóa này và ai đó đã gỡ: quyết định của admin, AI không thêm lại.
		return skip("admin_removed", nil), nil, false

	case p.verdict == aiVerdictSafe:
		if e != nil && e.Status == model.StatusBlacklist {
			return skip("safe_but_listed (nothing deleted; admin notified)", e), notify(store.AIActionSafeListed, e), false
		}

		return skip("recorded_safe", e), nil, false

	case p.verdict == aiVerdictSuspicious:
		if e == nil {
			return skip("needs_review (not blocked; admin notified)", nil), notify(store.AIActionSuspicious, nil), false
		}

		return skip("already_listed ("+strings.ToLower(e.Status)+")", e), nil, false

	case e != nil && e.Status == model.StatusWhitelist:
		return skip("whitelisted (admin notified)", e), notify(store.AIActionConflictWhitelist, e), false

	case e != nil && !st.AIOwned:
		if e.Category != p.category {
			return skip("admin_owned (AI suggests "+p.category+", admin notified)", e), notify(store.AIActionConflictAdmin, e), false
		}

		return skip("admin_owned (already listed as "+e.Category+")", e), nil, false

	case e != nil: // BLACKLIST, AI-owned
		if e.Category == p.category && e.RiskScore == p.risk {
			return skip("unchanged", e), nil, false
		}

		in := model.EntryInput{Category: p.category, RiskScore: p.risk, Source: "ai:" + k.Name, Note: aiNote(p), ExpiresAt: e.ExpiresAt}

		after, err := h.aiStore().UpdateEntryIfUnchanged(ctx, e.ID, in, e.UpdatedAt, actor)
		if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
			return skip("admin_modified (entry changed meanwhile; not overwritten)", e), nil, false
		} else if err != nil {
			h.Log.Error("ai update entry", "entry_id", e.ID, "err", err)
			return aiVerdictResult{Status: aiResultError, Reason: "internal_error (retry)"}, nil, false
		}

		if err := h.aiStore().RecordAIEntry(ctx, p.key, after, k.ID, k.Name); err != nil {
			h.Log.Error("ai record entry", "entry_id", after.ID, "err", err)
		}

		id := after.ID

		return aiVerdictResult{Status: aiResultUpdated, EntryID: &id}, notify(store.AIActionUpdated, &after), true
	}

	// Chưa có entry, verdict độc hại: tạo BLACKLIST.
	in := model.EntryInput{Status: model.StatusBlacklist, Category: p.category, RiskScore: p.risk, Source: "ai:" + k.Name, Note: aiNote(p)}

	created, err := h.aiStore().CreateEntry(ctx, p.key, in, actor)
	if errors.Is(err, store.ErrDuplicate) && retry {
		// Ai đó (lô khác, admin) vừa tạo cùng khóa: đọc lại và quyết định lại theo luật (thường là admin_owned/unchanged).
		sts, serr := h.aiStore().AIKeyStates(ctx, []normalize.Key{p.key})
		if serr == nil && len(sts) == 1 && sts[0].Entry != nil {
			return h.decideAIVerdict(ctx, k, actor, p, sts[0], false)
		}

		err = errors.Join(err, serr)
	}

	if err != nil {
		h.Log.Error("ai create entry", "err", err)
		return aiVerdictResult{Status: aiResultError, Reason: "internal_error (retry)"}, nil, false
	}

	if err := h.aiStore().RecordAIEntry(ctx, p.key, created, k.ID, k.Name); err != nil {
		h.Log.Error("ai record entry", "entry_id", created.ID, "err", err)
	}

	id := created.ID

	return aiVerdictResult{Status: aiResultCreated, EntryID: &id}, notify(store.AIActionCreated, &created), true
}

// aiNote là ghi chú của entry do AI ghi (tối đa 2000 byte như model.EntryInput.Validate).
func aiNote(p aiPrepared) string {
	s := fmt.Sprintf("AI verdict %s, confidence %.2f", p.verdict, p.confidence)
	if p.model != "" {
		s += ", model " + p.model
	}

	if p.reason != "" {
		s += ": " + p.reason
	}

	for len(s) > 2000 {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}

	return s
}

// truncate cắt s còn tối đa n byte (người gọi bỏ rune dở dang bằng strings.ToValidUTF8).
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return s[:n]
}
