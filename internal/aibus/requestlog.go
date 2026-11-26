package aibus

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"vsf/internal/metrics"
	"vsf/internal/store"
	"vsf/internal/urlreview"
)

// CheckEvent là một mục đã check, do handler đưa vào SAU khi response đã gửi. Normalized là giá trị đã chuẩn hóa
// (rỗng nếu không hợp lệ); nó chỉ nằm trong RAM của pod tới khi được niêm phong.
type CheckEvent struct {
	At         time.Time
	KeyID      int64
	Endpoint   string // check | batch
	Type       string
	Normalized string
	Result     string // blacklisted | whitelisted | clean | invalid
	EntryID    int64
	RiskLevel  int8
	Lookalike  string
}

// Sealer niêm phong giá trị trước khi rời pod (*seal.Sealer thỏa mãn).
type Sealer interface {
	Seal(plaintext, aad string) ([]byte, error)
	Blind(typ, matchType, value string) []byte
	Version() int16
}

const requestAAD = "check_requests.value"

// wireRequest là tin trên topic check.requests: chỉ có giá trị đã niêm phong.
type wireRequest struct {
	TS         int64  `json:"ts"` // Unix nano
	KeyID      int64  `json:"k"`
	Endpoint   string `json:"e"`
	Type       string `json:"t"`
	Result     string `json:"r"`
	EntryID    int64  `json:"id,omitempty"`
	RiskLevel  int8   `json:"rl,omitempty"`
	Lookalike  string `json:"lk,omitempty"`
	Blind      []byte `json:"b"`
	Enc        []byte `json:"v"`
	KeyVersion int16  `json:"kv"`
}

// Recorder nhận sự kiện từ đường check (Record: không chặn, không I/O) và gửi Kafka ở nền.
type Recorder struct {
	ch     chan CheckEvent
	cl     *kgo.Client
	sealer Sealer
	log    *slog.Logger
	spool  *spool // nil = không có hàng đợi đĩa: Kafka không nhận thì sự kiện bị bỏ

	dropBuffer, dropKafka, produced, sealErr, spooled, replayed func()
}

// SpoolConfig: hàng đợi đĩa cho sự kiện Kafka chưa nhận. Dir rỗng hoặc MaxBytes <= 0 = tắt.
type SpoolConfig struct {
	Dir      string
	MaxBytes int64
}

// NewRecorder tạo Recorder; buffer là số sự kiện chờ tối đa trong RAM. Gọi Run để bắt đầu gửi, Close khi tắt.
func NewRecorder(brokers []string, sealer Sealer, buffer int, sp SpoolConfig, log *slog.Logger) (*Recorder, error) {
	// Nhật ký không cần acks=all: chờ một broker là đủ, và rẻ hơn. Bộ đệm của client có giới hạn: Kafka chết thì
	// TryProduce báo lỗi ngay thay vì giữ RAM vô hạn.
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.RequiredAcks(kgo.LeaderAck()),
		kgo.DisableIdempotentWrite(),
		kgo.ProducerBatchCompression(kgo.Lz4Compression()),
		kgo.ProducerLinger(5*time.Millisecond),
		kgo.MaxBufferedRecords(buffer),
		kgo.RecordDeliveryTimeout(30*time.Second),
	)
	if err != nil {
		return nil, err
	}

	m := metrics.RequestLogEvents
	r := &Recorder{ch: make(chan CheckEvent, buffer), cl: cl, sealer: sealer, log: log,
		dropBuffer: m.WithLabelValues("dropped_buffer").Inc, dropKafka: m.WithLabelValues("dropped_kafka").Inc,
		produced: m.WithLabelValues("produced").Inc, sealErr: m.WithLabelValues("seal_error").Inc,
		spooled: m.WithLabelValues("spooled").Inc, replayed: m.WithLabelValues("replayed").Inc}

	if sp.Dir != "" && sp.MaxBytes > 0 {
		if r.spool, err = openSpool(sp.Dir, sp.MaxBytes); err != nil {
			cl.Close()
			return nil, fmt.Errorf("request log spool %s: %w", sp.Dir, err)
		}

		if n := r.spool.bytes(); n > 0 {
			log.Info("request log: events left on disk by the previous run will be sent again", "bytes", n)
		}
	}

	return r, nil
}

// SpoolBytes là dung lượng sự kiện đang chờ trên đĩa (0 khi không có spool).
func (r *Recorder) SpoolBytes() int64 {
	if r.spool == nil {
		return 0
	}

	return r.spool.bytes()
}

// Record đưa một sự kiện vào bộ đệm. Không bao giờ chặn: bộ đệm đầy thì bỏ sự kiện (đếm dropped_buffer).
func (r *Recorder) Record(ev CheckEvent) {
	select {
	case r.ch <- ev:
	default:
		r.dropBuffer()
	}
}

// recordWorkers: niêm phong + mã hóa JSON tốn ~2–3 µs mỗi sự kiện; hai goroutine đủ cho hàng trăm nghìn sự kiện/giây.
const recordWorkers = 2

// Run niêm phong và gửi sự kiện cho tới khi ctx bị hủy, rồi gửi nốt phần còn trong bộ đệm (tối đa 5 s).
func (r *Recorder) Run(ctx context.Context) {
	var wg sync.WaitGroup

	for range recordWorkers {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for {
				select {
				case ev := <-r.ch:
					r.send(ev)
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	if r.spool != nil {
		wg.Add(1)

		go func() { defer wg.Done(); r.runSpool(ctx) }()
	}

	wg.Wait()

	for len(r.ch) > 0 {
		r.send(<-r.ch)
	}

	flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	if err := r.cl.Flush(flush); err != nil {
		r.log.Warn("request log flush on shutdown", "err", err)
	}
}

// Close đóng client Kafka (sau Run). Sự kiện còn trong client lúc đóng rơi xuống đĩa (nếu có spool).
func (r *Recorder) Close() {
	r.cl.Close()

	if r.spool != nil {
		r.spool.close()
	}
}

// runSpool ghi spool xuống đĩa mỗi giây và gửi lại các đoạn mỗi 5 s (Kafka chưa lên thì thử lại sau, backoff tới 1 phút).
func (r *Recorder) runSpool(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()

	next, wait := time.Now().Add(5*time.Second), 5*time.Second

	for {
		select {
		case <-ctx.Done():
			r.spool.flush()
			return
		case <-tick.C:
		}

		r.spool.flush()

		if time.Now().Before(next) || r.spool.bytes() == 0 {
			continue
		}

		n, err := r.spool.replay(func(vals [][]byte) error {
			recs := make([]*kgo.Record, len(vals))
			for i, v := range vals {
				recs[i] = &kgo.Record{Topic: TopicCheckRequests, Value: v}
			}

			sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()

			return r.cl.ProduceSync(sctx, recs...).FirstErr()
		})

		for range n {
			r.replayed()
		}

		if err != nil {
			wait = min(wait*2, time.Minute)
			if ctx.Err() == nil {
				r.log.Warn("request log: replay from disk failed, will retry", "sent", n, "wait", wait.String(), "err", err)
			}
		} else {
			wait = 5 * time.Second
			if n > 0 {
				r.log.Info("request log: events from disk sent to kafka", "events", n)
			}
		}

		next = time.Now().Add(wait)
	}
}

func (r *Recorder) send(ev CheckEvent) {
	value, err := r.encode(ev)
	if err != nil {
		r.sealErr()
		return
	}

	r.cl.TryProduce(context.Background(), &kgo.Record{Topic: TopicCheckRequests, Value: value}, func(rec *kgo.Record, err error) {
		if err != nil {
			// Kafka không nhận (chết, chậm quá 30 s, bộ đệm client đầy): giữ trên đĩa để gửi lại; spool đầy mới bỏ.
			if r.spool != nil && r.spool.add(rec.Value) {
				r.spooled()
			} else {
				r.dropKafka()
			}

			return
		}

		r.produced()
	})
}

// encode niêm phong giá trị. URL được che giá trị tham số trước (như hàng đợi AI); chỉ mục blind tính trên giá trị
// đầy đủ đã chuẩn hóa để tìm lại mọi lượt check của cùng một giá trị.
func (r *Recorder) encode(ev CheckEvent) ([]byte, error) {
	w := wireRequest{TS: ev.At.UnixNano(), KeyID: ev.KeyID, Endpoint: ev.Endpoint, Type: ev.Type, Result: ev.Result,
		EntryID: ev.EntryID, RiskLevel: ev.RiskLevel, Lookalike: ev.Lookalike, Blind: []byte{}, Enc: []byte{},
		KeyVersion: r.sealer.Version()}

	if ev.Normalized != "" {
		shown := ev.Normalized
		if ev.Type == "url" {
			shown, _, _ = urlreview.Mask(ev.Normalized)
		}

		enc, err := r.sealer.Seal(shown, requestAAD)
		if err != nil {
			return nil, err
		}

		w.Enc, w.Blind = enc, r.sealer.Blind(ev.Type, "exact", ev.Normalized)
	}

	return json.Marshal(w)
}

// RequestStore là phần Store mà writer cần (satisfied by *store.Store).
type RequestStore interface {
	CopyRequests(ctx context.Context, rows []store.RequestRow) (int64, error)
	EnsureRequestPartitions(ctx context.Context, from, to time.Time) error
	DropRequestPartitionsBefore(ctx context.Context, day time.Time) (int, error)
}

// requestBatch: số tin mỗi lần COPY. ~1 MB mỗi lô; ở 6.000 sự kiện/s mỗi pod ghi vài lô mỗi giây.
const requestBatch = 5000

// RunRequestLog đọc check.requests và ghi Postgres bằng COPY cho tới khi ctx bị hủy. Lỗi DB: lô được ghi lại sau
// backoff, offset chưa commit nên không mất. Mỗi giờ tạo partition cho hai ngày tới và xóa ngày quá retentionDays.
func RunRequestLog(ctx context.Context, log *slog.Logger, brokers []string, st RequestStore, retentionDays int) {
	go maintainPartitions(ctx, log, st, retentionDays)

	written, bad, dbErr := metrics.RequestLogRows.WithLabelValues("written"), metrics.RequestLogRows.WithLabelValues("bad"),
		metrics.RequestLogRows.WithLabelValues("db_error")

	Consume(ctx, log, brokers, GroupRequestLog, TopicCheckRequests, requestBatch, func(ctx context.Context, msgs []Message) error {
		rows := make([]store.RequestRow, 0, len(msgs))

		for _, m := range msgs {
			var w wireRequest
			if err := json.Unmarshal(m.Value, &w); err != nil || w.TS == 0 {
				bad.Inc() // tin hỏng không bao giờ ghi được: bỏ qua thay vì chặn cả partition
				continue
			}

			rows = append(rows, store.RequestRow{TS: time.Unix(0, w.TS).UTC(), APIKeyID: w.KeyID, Endpoint: w.Endpoint,
				Type: w.Type, Result: w.Result, EntryID: w.EntryID, RiskLevel: int16(w.RiskLevel), Lookalike: w.Lookalike,
				Blind: w.Blind, Enc: w.Enc, KeyVersion: w.KeyVersion})
		}

		n, err := st.CopyRequests(ctx, rows)
		if err != nil {
			dbErr.Add(float64(len(rows)))
			return err
		}

		written.Add(float64(n))

		return nil
	})
}

func maintainPartitions(ctx context.Context, log *slog.Logger, st RequestStore, retentionDays int) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()

	for {
		now := time.Now().UTC()

		if err := st.EnsureRequestPartitions(ctx, now, now.Add(48*time.Hour)); err != nil && ctx.Err() == nil {
			log.Warn("request log: create partitions", "err", err)
		}

		// Giữ hôm nay và retentionDays-1 ngày trước (7 = 7 ngày lịch gần nhất).
		cut := now.Truncate(24 * time.Hour).Add(-time.Duration(retentionDays-1) * 24 * time.Hour)
		if n, err := st.DropRequestPartitionsBefore(ctx, cut); err != nil && ctx.Err() == nil {
			log.Warn("request log: drop old partitions", "err", err)
		} else if n > 0 {
			log.Info("request log: dropped old days", "partitions", n, "before", cut.Format("2006-01-02"))
		}

		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
