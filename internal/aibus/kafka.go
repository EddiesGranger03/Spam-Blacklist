// Package aibus nối server với Kafka.
//
//   - check.requests: mỗi mục đã check (sau khi response đã gửi), giá trị đã niêm phong; consumer ghi Postgres theo lô.
//   - url.review.requests: URL đáng ngờ chưa có trong DB, gửi cho bộ phận AI (giá trị tham số đã che).
//   - url.review.verdicts: bộ phận AI gửi kết luận; consumer của backend kiểm tra rồi mới ghi DB.
//   - url.review.results: backend báo lại kết quả từng kết luận (đã ghi, bỏ qua và lý do, không hợp lệ).
//
// Bộ phận AI chỉ thấy Kafka, không bao giờ kết nối DB. Đường check không bao giờ chờ Kafka: sự kiện đi qua bộ đệm
// có giới hạn trong RAM, đầy thì bỏ và đếm.
package aibus

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
)

// Topic names.
const (
	TopicCheckRequests  = "check.requests"
	TopicReviewRequests = "url.review.requests"
	TopicReviewVerdicts = "url.review.verdicts"
	TopicReviewResults  = "url.review.results"
)

// Consumer groups of the server.
const (
	GroupRequestLog = "vsf-request-log"
	GroupVerdicts   = "vsf-ai-verdicts"
)

type topicSpec struct {
	name       string
	partitions int32
	retention  time.Duration
}

// Retention trên Kafka chỉ là vùng đệm: check.requests đã nằm trong Postgres (giữ REQUEST_LOG_RETENTION_DAYS).
var topics = []topicSpec{
	{TopicCheckRequests, 6, 24 * time.Hour},
	{TopicReviewRequests, 3, 72 * time.Hour},
	{TopicReviewVerdicts, 3, 7 * 24 * time.Hour},
	{TopicReviewResults, 3, 7 * 24 * time.Hour},
}

// EnsureTopics tạo các topic còn thiếu (topic đã có thì giữ nguyên). Replication theo mặc định của broker.
func EnsureTopics(ctx context.Context, brokers []string) error {
	cl, err := kgo.NewClient(kgo.SeedBrokers(brokers...))
	if err != nil {
		return err
	}
	defer cl.Close()

	adm := kadm.NewClient(cl)

	var errs []error

	for _, t := range topics {
		ret := fmt.Sprint(t.retention.Milliseconds())
		comp := "lz4"

		res, err := adm.CreateTopic(ctx, t.partitions, -1, map[string]*string{"retention.ms": &ret, "compression.type": &comp}, t.name)
		if err == nil {
			err = res.Err
		}

		if err != nil && !errors.Is(err, kerr.TopicAlreadyExists) {
			errs = append(errs, fmt.Errorf("create topic %s: %w", t.name, err))
		}
	}

	return errors.Join(errs...)
}

// NewProducer tạo client gửi tin bền (acks=all, idempotent): kết luận và kết quả của AI, URL cần đánh giá.
func NewProducer(brokers []string, extra ...kgo.Opt) (*kgo.Client, error) {
	opts := []kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.ProducerBatchCompression(kgo.Lz4Compression()),
		kgo.RecordDeliveryTimeout(30 * time.Second),
	}

	return kgo.NewClient(append(opts, extra...)...)
}

// Message là một tin đã đọc từ Kafka.
type Message struct {
	Key, Value []byte
	Topic      string
	Partition  int32
	Offset     int64
}

// Handler xử lý một lô. Lỗi = chưa xử lý xong: lô được xử lý lại (sau backoff) và offset KHÔNG được commit, nên mọi
// handler phải idempotent.
type Handler func(ctx context.Context, msgs []Message) error

// Consume đọc topic theo consumer group cho tới khi ctx bị hủy, mỗi lần tối đa maxRecords tin. Offset chỉ được commit
// sau khi handler trả nil (at-least-once). Kafka mất kết nối thì client tự nối lại; không có gì chặn đường check.
func Consume(ctx context.Context, log *slog.Logger, brokers []string, group, topic string, maxRecords int, h Handler) {
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(topic),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(), // không đổi phân vùng giữa lúc xử lý và commit một lô
		kgo.FetchMaxWait(500*time.Millisecond),
	)
	if err != nil {
		log.Error("kafka consumer", "group", group, "err", err)
		<-ctx.Done()

		return
	}
	defer cl.Close()

	for ctx.Err() == nil {
		fetches := cl.PollRecords(ctx, maxRecords)
		if ctx.Err() != nil {
			cl.AllowRebalance()
			return
		}

		fetches.EachError(func(t string, p int32, err error) {
			log.Warn("kafka fetch", "topic", t, "partition", p, "err", err)
		})

		recs := fetches.Records()
		if len(recs) == 0 {
			cl.AllowRebalance()
			continue
		}

		msgs := make([]Message, len(recs))
		for i, r := range recs {
			msgs[i] = Message{Key: r.Key, Value: r.Value, Topic: r.Topic, Partition: r.Partition, Offset: r.Offset}
		}

		if !retry(ctx, log, group, func() error { return h(ctx, msgs) }) {
			cl.AllowRebalance()
			return
		}

		// Commit cả khi ctx vừa bị hủy (đang tắt): lô đã xử lý xong thì không để Kafka giao lại.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if err := cl.CommitRecords(cctx, recs...); err != nil {
			// Không commit được thì lô có thể được giao lại một lần nữa (handler idempotent).
			log.Warn("kafka commit", "group", group, "err", err)
		}

		cancel()

		cl.AllowRebalance()
	}
}

// retry chạy fn tới khi thành công (backoff 0,5 s .. 30 s). false = ctx bị hủy trước khi thành công.
func retry(ctx context.Context, log *slog.Logger, what string, fn func() error) bool {
	wait := 500 * time.Millisecond

	for {
		err := fn()
		if err == nil {
			return true
		}

		if ctx.Err() != nil {
			return false
		}

		log.Warn("kafka batch failed, retrying", "what", what, "wait", wait.String(), "err", err)

		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}

		wait = min(wait*2, 30*time.Second)
	}
}

// Publish gửi các tin và chờ Kafka xác nhận (dùng cho tin không được mất: URL cần đánh giá, kết quả cho AI).
func Publish(ctx context.Context, cl *kgo.Client, topic string, msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}

	recs := make([]*kgo.Record, len(msgs))
	for i, m := range msgs {
		recs[i] = &kgo.Record{Topic: topic, Key: m.Key, Value: m.Value}
	}

	return cl.ProduceSync(ctx, recs...).FirstErr()
}

// TopicPublisher gửi vào một topic cố định (thỏa handler.AIResultPublisher).
type TopicPublisher struct {
	Client *kgo.Client
	Topic  string
}

// Publish gửi và chờ Kafka xác nhận.
func (p TopicPublisher) Publish(ctx context.Context, msgs []Message) error {
	return Publish(ctx, p.Client, p.Topic, msgs)
}
