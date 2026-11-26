package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"vsf/internal/aibus"
	"vsf/internal/config"
	"vsf/internal/handler"
	"vsf/internal/metrics"
	"vsf/internal/seal"
	"vsf/internal/store"
)

// kafkaParts là những gì server dùng Kafka cho. Mọi trường nil khi KAFKA_BROKERS rỗng.
type kafkaParts struct {
	conn     aibus.Conn      // địa chỉ + đăng nhập + TLS, dùng cho mọi client
	recorder *aibus.Recorder // nhật ký request (REQUEST_LOG_ENABLED)
	reliable *kgo.Client     // gửi bền: URL cần đánh giá, kết quả cho AI (AI_TRANSPORT=kafka)
	logStore *store.Store    // pool Postgres riêng của writer nhật ký
	stopRec  context.CancelFunc
	recDone  chan struct{}
}

// setupKafka tạo topic (nếu được phép) và các client cần cho cấu hình hiện tại.
func setupKafka(ctx context.Context, cfg config.Config, sl *seal.Sealer, log *slog.Logger) (*kafkaParts, error) {
	k := &kafkaParts{}
	if len(cfg.KafkaBrokers) == 0 {
		return k, nil
	}

	conn, err := aibus.NewConn(aibus.Settings{Brokers: cfg.KafkaBrokers, SASLMechanism: cfg.KafkaSASLMechanism,
		Username: cfg.KafkaUsername, Password: cfg.KafkaPassword, TLS: cfg.KafkaTLS, CAFile: cfg.KafkaTLSCAFile,
		ServerName: cfg.KafkaTLSServerName})
	if err != nil {
		return k, err
	}

	k.conn = conn

	if !conn.Secure() {
		log.Warn("kafka without authentication or TLS: only acceptable on a developer machine",
			"sasl", cfg.KafkaSASLMechanism, "tls", cfg.KafkaTLS)
	} else {
		log.Info("kafka authentication enabled", "sasl", cfg.KafkaSASLMechanism, "user", cfg.KafkaUsername, "tls", true)
	}

	if cfg.KafkaCreateTopics {
		tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := aibus.EnsureTopics(tctx, conn)

		cancel()

		if err != nil {
			// Không dừng server: đường check không cần Kafka. Topic thiếu thì gửi lỗi và được đếm trên metric.
			log.Warn("kafka: could not create topics (is Kafka up?)", "brokers", cfg.KafkaBrokers, "err", err)
		}
	}

	if cfg.RequestLogEnabled {
		rec, err := aibus.NewRecorder(conn, sl, cfg.RequestLogBuffer, aibus.SpoolConfig{Dir: cfg.RequestLogSpoolDir,
			MaxBytes: int64(cfg.RequestLogSpoolMaxMB) << 20}, log)
		if err != nil {
			return k, err
		}

		k.recorder = rec
		log.Info("request log enabled", "topic", aibus.TopicCheckRequests, "retention_days", cfg.RequestLogRetentionDays,
			"spool_dir", cfg.RequestLogSpoolDir, "spool_max_mb", cfg.RequestLogSpoolMaxMB)
		metrics.RegisterFuncs([]metrics.FuncMetric{{Name: "vsf_request_log_spool_bytes",
			Help: "Request log events kept on disk because Kafka did not take them (sent again when it is back).",
			F:    func() float64 { return float64(rec.SpoolBytes()) }}})
	}

	if cfg.AITransport == config.AITransportKafka {
		cl, err := aibus.NewProducer(conn)
		if err != nil {
			k.close()
			return k, err
		}

		k.reliable = cl
		log.Info("ai traffic goes through kafka", "requests", aibus.TopicReviewRequests, "verdicts", aibus.TopicReviewVerdicts,
			"results", aibus.TopicReviewResults, "api_key_id", cfg.AIKafkaAPIKeyID)
	}

	return k, nil
}

// results trả publisher cho handler (nil khi AI không đi qua Kafka).
func (k *kafkaParts) results() handler.AIResultPublisher {
	if k.reliable == nil {
		return nil
	}

	return aibus.TopicPublisher{Client: k.reliable, Topic: aibus.TopicReviewResults}
}

// start chạy các vòng nền Kafka (sau khi server đã ready).
func (k *kafkaParts) start(ctx context.Context, log *slog.Logger, cfg config.Config, h *handler.Handler, st *store.Store) {
	if k.recorder != nil {
		// Recorder có ctx riêng: khi tắt, nó gửi nốt bộ đệm sau khi HTTP server đã ngừng nhận request (close).
		rctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		k.stopRec, k.recDone = cancel, make(chan struct{})

		go func() {
			defer close(k.recDone)
			supervise(rctx, log, "request-log-producer", loopRestartDelay, k.recorder.Run)
		}()

		ls, err := st.WithOwnPool(ctx, cfg.RequestLogPGMaxConns)
		if err != nil {
			log.Error("request log: open postgres pool; rows stay in kafka until restart", "err", err)
		} else {
			k.logStore = ls
			metrics.RegisterFuncs([]metrics.FuncMetric{{Name: "vsf_db_request_log_pool_in_use",
				Help: "Postgres connections in use by the request log writer (REQUEST_LOG_PG_MAX_CONNS).",
				F:    func() float64 { n, _ := ls.PoolStats(); return float64(n) }}})

			go supervise(ctx, log, "request-log-writer", loopRestartDelay, func(c context.Context) {
				aibus.RunRequestLog(c, log, k.conn, ls, cfg.RequestLogRetentionDays)
			})
		}
	}

	if k.reliable != nil {
		const maxBatch = 500 // lô Kafka: tối đa 500 kết luận mỗi lần (mỗi mục là một transaction)

		go supervise(ctx, log, "ai-verdicts-kafka", loopRestartDelay, func(c context.Context) {
			aibus.Consume(c, log, k.conn, aibus.GroupVerdicts, aibus.TopicReviewVerdicts, maxBatch, h.ProcessAIKafka)
		})
	}
}

// close dừng recorder (gửi nốt bộ đệm, tối đa ~5 s) và đóng các client.
func (k *kafkaParts) close() {
	if k.stopRec != nil {
		k.stopRec()
		<-k.recDone
	}

	if k.recorder != nil {
		k.recorder.Close()
	}

	if k.reliable != nil {
		k.reliable.Close()
	}

	if k.logStore != nil {
		k.logStore.Close()
	}
}
