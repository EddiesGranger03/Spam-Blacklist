package aibus

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"vsf/internal/metrics"
	"vsf/internal/model"
	"vsf/internal/normalize"
	"vsf/internal/store"
)

// ReviewRequest là tin trên url.review.requests: thứ bộ phận AI nhận được (giống một mục của GET /v1/ai/queue).
type ReviewRequest struct {
	URL       string    `json:"url"`              // đã che giá trị tham số
	Target    string    `json:"block_target"`     // host/path sẽ bị chặn nếu AI kết luận độc hại
	MatchType string    `json:"block_match_type"` // exact | prefix | domain
	Level     string    `json:"level"`            // dangerous | suspicious | sample
	Score     float64   `json:"score"`
	Reasons   []string  `json:"reasons"`
	Hits      int64     `json:"hits"`
	SeenAt    time.Time `json:"seen_at"`
	// Token chứng minh (block_target, block_match_type) do server phát: AI gửi kèm trong kết luận, server chỉ dùng cặp
	// đó khi token khớp, nên AI không đổi được thứ bị chặn của một tin đã nhận.
	Token string `json:"review_token"`
}

// Blinder tính HMAC có khóa (*seal.Sealer thỏa mãn).
type Blinder interface {
	Blind(typ, matchType, value string) []byte
}

// Tokens ký và kiểm tra review_token (HMAC bằng pepper của server, qua Sealer.Blind).
type Tokens struct{ s Blinder }

// NewTokens tạo bộ ký token.
func NewTokens(s Blinder) Tokens { return Tokens{s} }

// Sign trả token của (target, matchType).
func (t Tokens) Sign(target, matchType string) string {
	return hex.EncodeToString(t.s.Blind("url_review_token", matchType, target))
}

// Valid kiểm tra token (so sánh thời gian hằng).
func (t Tokens) Valid(token, target, matchType string) bool {
	if t.s == nil {
		return false
	}

	got, err := hex.DecodeString(token)
	return err == nil && hmac.Equal(got, t.s.Blind("url_review_token", matchType, target))
}

// Finder tra entry đang có (*store.Store thỏa mãn).
type Finder interface {
	FindMatches(ctx context.Context, keys []normalize.Key) ([]model.Entry, error)
}

// ReviewWriter thay bảng url_review_queue bằng topic url.review.requests (thỏa urlreview.Store). Một link đã gửi thì
// không gửi lại trong ttl (nhớ trong RAM của pod, tối đa max link), để AI không nhận lặp mỗi lần link được check.
type ReviewWriter struct {
	Finder
	cl     *kgo.Client
	tokens Tokens
	ttl    time.Duration
	max    int

	mu   sync.Mutex
	sent map[string]time.Time
}

// NewReviewWriter tạo writer. ttl: không gửi lại cùng link trong khoảng này; max: số link nhớ tối đa.
func NewReviewWriter(f Finder, cl *kgo.Client, tokens Tokens, ttl time.Duration, max int) *ReviewWriter {
	return &ReviewWriter{Finder: f, cl: cl, tokens: tokens, ttl: ttl, max: max, sent: map[string]time.Time{}}
}

func levelName(l int) string {
	switch l {
	case 2:
		return "dangerous"
	case 1:
		return "suspicious"
	default:
		return "sample"
	}
}

// EnqueueReviews gửi các link chưa gửi trong ttl và chờ Kafka xác nhận. Lỗi = cả lô bị bỏ (urlreview đếm "error").
func (w *ReviewWriter) EnqueueReviews(ctx context.Context, items []store.ReviewItem, _ time.Duration) error {
	now := time.Now()

	w.mu.Lock()
	fresh := items[:0:0]

	for _, it := range items {
		if t, ok := w.sent[it.URL]; ok && now.Sub(t) < w.ttl {
			continue
		}

		fresh = append(fresh, it)
	}
	w.mu.Unlock()

	metrics.KafkaAI.WithLabelValues("review_known").Add(float64(len(items) - len(fresh)))

	msgs := make([]Message, len(fresh))

	for i, it := range fresh {
		v, err := json.Marshal(ReviewRequest{URL: it.URL, Target: it.Target, MatchType: it.MatchType, Level: levelName(it.Level),
			Score: it.Score, Reasons: it.Reasons, Hits: it.Hits, SeenAt: now.UTC(), Token: w.tokens.Sign(it.Target, it.MatchType)})
		if err != nil {
			return err
		}

		msgs[i] = Message{Key: []byte(it.Target), Value: v}
	}

	if err := Publish(ctx, w.cl, TopicReviewRequests, msgs); err != nil {
		metrics.KafkaAI.WithLabelValues("review_error").Add(float64(len(msgs)))
		return err
	}

	metrics.KafkaAI.WithLabelValues("review_sent").Add(float64(len(msgs)))

	w.mu.Lock()
	defer w.mu.Unlock()

	if len(w.sent)+len(fresh) > w.max {
		for k, t := range w.sent { // bỏ link đã quá ttl; còn đầy thì quên hết (chỉ làm AI nhận lại vài link)
			if now.Sub(t) >= w.ttl {
				delete(w.sent, k)
			}
		}

		if len(w.sent)+len(fresh) > w.max {
			clear(w.sent)
		}
	}

	for _, it := range fresh {
		w.sent[it.URL] = now
	}

	return nil
}

// PurgeReviews: Kafka tự xóa tin theo retention của topic, không có gì để dọn.
func (w *ReviewWriter) PurgeReviews(context.Context, int) (int64, error) { return 0, nil }
