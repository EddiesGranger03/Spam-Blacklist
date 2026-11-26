package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"vsf/internal/aibus"
	"vsf/internal/checker"
	"vsf/internal/config"
	"vsf/internal/metrics"
	"vsf/internal/model"
	"vsf/internal/store"
)

// RequestRecorder nhận mỗi mục đã check (*aibus.Recorder thỏa mãn). Record không được chặn.
type RequestRecorder interface{ Record(aibus.CheckEvent) }

// AIResultPublisher gửi kết quả cho bộ phận AI và chờ Kafka xác nhận.
type AIResultPublisher interface {
	Publish(ctx context.Context, msgs []aibus.Message) error
}

// recordCheck đưa một mục đã check vào nhật ký request. Gọi SAU writeJSON: response không chờ bước này.
// bad != "" ghi đè kết quả (mục không hợp lệ).
func (h *Handler) recordCheck(r *http.Request, endpoint, typ string, res checker.Result, bad string) {
	if h.RequestLog == nil {
		return
	}

	ev := aibus.CheckEvent{At: time.Now(), Endpoint: endpoint, Type: typ, Normalized: res.Normalized, Result: bad,
		Lookalike: res.LookalikeReason}

	if k := apiKeyFrom(r); k != nil {
		ev.KeyID = k.ID
	}

	switch {
	case bad != "":
		ev.Normalized = ""
	case res.Blacklisted:
		ev.Result = "blacklisted"
	case res.Whitelisted:
		ev.Result = "whitelisted"
	default:
		ev.Result = "clean"
	}

	if res.Match != nil {
		ev.EntryID = res.Match.EntryID
	}

	if res.Risk != nil {
		ev.RiskLevel = 1
		if res.Risk.Level == "dangerous" {
			ev.RiskLevel = 2
		}
	}

	h.RequestLog.Record(ev)
}

// aiOverHTTP: khi AI_TRANSPORT=kafka, bộ phận AI chỉ đi qua Kafka; hai endpoint HTTP cũ trả 410.
func (h *Handler) aiOverHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Cfg.AITransport == config.AITransportKafka {
			writeErr(w, http.StatusGone, "AI traffic goes through Kafka (topics url.review.requests / url.review.verdicts)")
			return
		}

		next.ServeHTTP(w, r)
	})
}

// kafkaVerdict là một tin trên url.review.verdicts. Như một mục của POST /v1/ai/verdicts; review_token (từ
// url.review.requests) thay cho queue_id: khi có, url/match_type phải đúng block_target/block_match_type của tin đó.
type kafkaVerdict struct {
	URL         string   `json:"url"`
	MatchType   string   `json:"match_type"`
	Verdict     string   `json:"verdict"`
	Confidence  *float64 `json:"confidence"`
	Reason      string   `json:"reason"`
	Model       string   `json:"model"`
	ExternalID  string   `json:"external_id"`
	ReviewToken string   `json:"review_token"`
}

// kafkaResult là một tin trên url.review.results.
type kafkaResult struct {
	aiVerdictResult
	ReviewToken string `json:"review_token,omitempty"`
	Partition   int32  `json:"verdict_partition"`
	Offset      int64  `json:"verdict_offset"`
}

// Một mục lỗi tạm (status error/retry) được xử lý lại tối đa chừng này lần trong cùng lô.
const kafkaItemRetries = 3

// ProcessAIKafka xử lý một lô url.review.verdicts: cùng luật với POST /v1/ai/verdicts (admin thắng AI, không lật
// WHITELIST, idempotent), rồi gửi kết quả về url.review.results. Trả lỗi (lô được xử lý lại, chưa commit) khi DB không
// đọc được trạng thái hoặc chưa gửi được kết quả.
func (h *Handler) ProcessAIKafka(ctx context.Context, msgs []aibus.Message) error {
	metrics.KafkaAI.WithLabelValues("verdict_received").Add(float64(len(msgs)))

	k, err := h.Store.GetAPIKey(ctx, h.Cfg.AIKafkaAPIKeyID)
	if err != nil {
		return err
	}

	items := make([]aiVerdictItem, len(msgs))
	tokens := make([]string, len(msgs))
	tok := h.ReviewTokens

	for i, m := range msgs {
		var v kafkaVerdict

		dec := json.NewDecoder(bytes.NewReader(m.Value))
		dec.DisallowUnknownFields()

		if err := dec.Decode(&v); err != nil {
			metrics.KafkaAI.WithLabelValues("verdict_bad_message").Inc()
			items[i].reject = "invalid JSON message: " + err.Error()

			continue
		}

		items[i] = aiVerdictItem{URL: v.URL, MatchType: v.MatchType, Verdict: v.Verdict, Confidence: v.Confidence,
			Reason: v.Reason, Model: v.Model, ExternalID: v.ExternalID}
		tokens[i] = v.ReviewToken

		if v.ReviewToken != "" {
			if !tok.Valid(v.ReviewToken, v.URL, v.MatchType) {
				metrics.KafkaAI.WithLabelValues("verdict_bad_token").Inc()
				items[i].reject = "review_token does not match url and match_type (send block_target and block_match_type unchanged)"

				continue
			}

			items[i].needsAdmin = h.blockNeedsAdmin(store.ReviewItem{Target: v.URL})
		}
	}

	var results []aiVerdictResult

	if reason := aiKeyUnusable(k); reason != "" {
		metrics.KafkaAI.WithLabelValues("verdict_key_unusable").Add(float64(len(msgs)))

		results = make([]aiVerdictResult, len(items))
		for i := range items {
			results[i] = aiVerdictResult{Index: i, Status: aiResultInvalid, Reason: reason, ExternalID: items[i].ExternalID}
		}
	} else if results, err = h.processKafkaItems(ctx, &k, items); err != nil {
		return err
	}

	out := make([]aibus.Message, len(msgs))

	for i, res := range results {
		metrics.AIVerdicts.WithLabelValues(res.Status).Inc()

		v, err := json.Marshal(kafkaResult{aiVerdictResult: res, ReviewToken: tokens[i], Partition: msgs[i].Partition,
			Offset: msgs[i].Offset})
		if err != nil {
			return err
		}

		key := res.ExternalID
		if key == "" {
			key = strconv.Itoa(int(msgs[i].Partition)) + "/" + strconv.FormatInt(msgs[i].Offset, 10)
		}

		out[i] = aibus.Message{Key: []byte(key), Value: v}
	}

	// Kết luận đã được áp dụng; gửi kết quả có thể thử lại riêng mà không xử lý lại (xử lý lại vẫn đúng nhưng sẽ báo
	// "skipped" thay vì "created").
	for {
		err := h.AIResults.Publish(ctx, out)
		if err == nil {
			metrics.KafkaAI.WithLabelValues("result_sent").Add(float64(len(out)))
			return nil
		}

		h.Log.Warn("kafka: publish ai results, retrying", "err", err)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// processKafkaItems chạy processAIVerdicts, rồi xử lý lại tối đa kafkaItemRetries lần các mục bị lỗi tạm.
func (h *Handler) processKafkaItems(ctx context.Context, k *model.APIKey, items []aiVerdictItem) ([]aiVerdictResult, error) {
	results, err := h.processAIVerdicts(ctx, "kafka", k, items)
	if err != nil {
		return nil, err
	}

	for range kafkaItemRetries {
		var again []int

		for i, r := range results {
			if r.Status == aiResultError || r.Status == aiResultRetry {
				again = append(again, i)
			}
		}

		if len(again) == 0 || ctx.Err() != nil {
			break
		}

		time.Sleep(time.Second)

		sub := make([]aiVerdictItem, len(again))
		for j, i := range again {
			sub[j] = items[i]
		}

		res, err := h.processAIVerdicts(ctx, "kafka", k, sub)
		if err != nil {
			break // các mục vẫn mang status error/retry: AI gửi lại được
		}

		for j, i := range again {
			res[j].Index = i
			results[i] = res[j]
		}
	}

	return results, nil
}

// aiKeyUnusable: lý do key đại diện cho AI (AI_KAFKA_API_KEY_ID) không được ghi ("" = dùng được). Admin thu hồi key
// là cắt quyền ghi của AI qua Kafka ngay ở lô kế tiếp.
func aiKeyUnusable(k model.APIKey) string {
	switch {
	case k.Status != "active":
		return "ai api key is " + k.Status
	case k.ExpiresAt != nil && time.Now().After(*k.ExpiresAt):
		return "ai api key expired"
	case !k.HasScope(model.ScopeAIWrite):
		return "ai api key lacks scope ai_write"
	}

	return ""
}
