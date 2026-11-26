package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"vsf/internal/aibus"
)

// ai-sim kafka: đóng vai bộ phận AI khi AI_TRANSPORT=kafka. Không gọi HTTP API nào của VSF, không chạm DB:
//
//  1. đọc url.review.requests (consumer group -group), đánh giá chuỗi URL (heuristic hoặc một hãng AI);
//  2. gửi kết luận vào url.review.verdicts, kèm block_target/block_match_type/review_token nguyên như đã nhận;
//  3. với -in: gửi thêm kết luận cho các URL trong file (không có review_token);
//  4. đọc url.review.results và in tổng kết; dừng sau -for hoặc khi đã nhận đủ kết quả của -in.
//
//	ai-sim kafka -brokers localhost:9092 [-kafka-user vsf-ai -kafka-ca deploy/kafka/certs/ca.pem] [-mode M] [-model ID]
//	             [-in urls.txt] [-for 30s] [-out results.jsonl]
//
// Đăng nhập: -kafka-user (mặc định $KAFKA_USERNAME), mật khẩu CHỈ từ $KAFKA_PASSWORD (không qua cờ: lộ trong danh sách
// tiến trình). Có user thì mặc định SCRAM-SHA-512 + TLS.

type kafkaRequest = aibus.ReviewRequest

type kafkaVerdictMsg struct {
	URL         string  `json:"url"`
	MatchType   string  `json:"match_type,omitempty"`
	Verdict     string  `json:"verdict"`
	Confidence  float64 `json:"confidence"`
	Reason      string  `json:"reason,omitempty"`
	Model       string  `json:"model,omitempty"`
	ExternalID  string  `json:"external_id,omitempty"`
	ReviewToken string  `json:"review_token,omitempty"`
}

type kafkaResultMsg struct {
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
	EntryID     int64  `json:"entry_id,omitempty"`
	MatchType   string `json:"match_type,omitempty"`
	Value       string `json:"value,omitempty"`
	ExternalID  string `json:"external_id,omitempty"`
	ReviewToken string `json:"review_token,omitempty"`
}

func cmdKafka(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("kafka", flag.ContinueOnError)
	c := config{}
	brokers := fs.String("brokers", "localhost:9092", "Kafka brokers, comma separated")
	group := fs.String("group", "ai-sim", "consumer group for url.review.requests and url.review.results")
	kuser := fs.String("kafka-user", os.Getenv("KAFKA_USERNAME"), "Kafka SASL user (password from $KAFKA_PASSWORD)")
	kmech := fs.String("kafka-sasl", "SCRAM-SHA-512", "SASL mechanism when -kafka-user is set")
	kca := fs.String("kafka-ca", os.Getenv("KAFKA_TLS_CA_FILE"), "CA file (PEM) of the broker certificate")
	ktls := fs.Bool("kafka-tls", true, "use TLS when -kafka-user is set")
	dur := fs.Duration("for", 30*time.Second, "stop after this long (0 = until Ctrl+C)")
	fs.StringVar(&c.mode, "mode", "heuristic", modeList)
	fs.StringVar(&c.model, "model", "", "model id (see run)")
	fs.StringVar(&c.aiURL, "ai-url", "", "base URL of an OpenAI-compatible API (ollama, compat)")
	fs.StringVar(&c.in, "in", "", "also send verdicts for the URLs in this file (one per line)")
	fs.StringVar(&c.out, "out", "", "write results as JSONL to this file")
	fs.StringVar(&c.runID, "run-id", "", "prefix mixed into external_id")

	if err := fs.Parse(args); err != nil {
		return err
	}

	c.claudeKey = os.Getenv("ANTHROPIC_API_KEY")
	if env := providers[c.mode].keyEnv; env != "" {
		c.aiKey = os.Getenv(env)
	}

	cl, err := newClassifier(c, os.Stderr)
	if err != nil {
		return err
	}

	an, err := NewAnalyzer()
	if err != nil {
		return err
	}

	var direct []string

	if c.in != "" {
		f, err := os.Open(c.in) // #nosec G304 -- input path is a flag of an operator-run tool
		if err != nil {
			return err
		}

		direct, err = readURLs(f)
		_ = f.Close()

		if err != nil {
			return err
		}
	}

	var out io.Writer
	if c.out != "" {
		f, err := os.Create(c.out) // #nosec G304 -- output path is a flag of an operator-run tool
		if err != nil {
			return err
		}
		defer f.Close()

		out = f
	}

	if *dur > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *dur)

		defer cancel()
	}

	st := aibus.Settings{Brokers: strings.Split(*brokers, ",")}
	if *kuser != "" {
		st.SASLMechanism, st.Username, st.Password, st.TLS, st.CAFile = *kmech, *kuser, os.Getenv("KAFKA_PASSWORD"), *ktls, *kca
	}

	conn, err := aibus.NewConn(st)
	if err != nil {
		return err
	}

	sum, err := runKafka(ctx, conn, *group, an, cl, c, direct, out)
	printKafkaSummary(os.Stdout, sum)

	return err
}

type kafkaSummary struct {
	Requests, Sent int
	Verdicts       map[string]int
	Statuses       map[string]int
}

func printKafkaSummary(w io.Writer, s kafkaSummary) {
	_, _ = fmt.Fprintf(w, "requests_received=%d verdicts_sent=%d results_received=%d\nverdicts: %s\nstatuses: %s\n",
		s.Requests, s.Sent, sumMap(s.Statuses), kv(s.Verdicts), kv(s.Statuses))
}

func sumMap(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}

	return n
}

func runKafka(ctx context.Context, conn aibus.Conn, group string, an *Analyzer, cl Classifier, c config, direct []string,
	out io.Writer) (kafkaSummary, error) {
	sum := kafkaSummary{Verdicts: map[string]int{}, Statuses: map[string]int{}}

	prod, err := aibus.NewProducer(conn)
	if err != nil {
		return sum, err
	}
	defer prod.Close()

	cons, err := kgo.NewClient(conn.Opts(kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(aibus.TopicReviewRequests, aibus.TopicReviewResults), kgo.FetchMaxWait(500*time.Millisecond))...)
	if err != nil {
		return sum, err
	}
	defer cons.Close()

	decide := func(shown string) Record {
		recs := classifyAll(ctx, an, cl, c, []string{shown}, io.Discard)
		return recs[0]
	}

	send := func(msgs []aibus.Message) error {
		if err := aibus.Publish(ctx, prod, aibus.TopicReviewVerdicts, msgs); err != nil {
			return err
		}

		sum.Sent += len(msgs)

		return nil
	}

	var first []aibus.Message

	for _, u := range direct {
		rec := decide(u)
		sum.Verdicts[rec.Verdict]++
		first = append(first, verdictMsg(kafkaVerdictMsg{URL: u, Verdict: rec.Verdict, Confidence: rec.Confidence,
			Reason: rec.Reason, Model: rec.Model, ExternalID: rec.ExternalID}))
	}

	if err := send(first); err != nil {
		return sum, err
	}

	for ctx.Err() == nil {
		fetches := cons.PollFetches(ctx)
		if ctx.Err() != nil {
			break
		}

		var batch []aibus.Message

		fetches.EachRecord(func(r *kgo.Record) {
			switch r.Topic {
			case aibus.TopicReviewRequests:
				var req kafkaRequest
				if json.Unmarshal(r.Value, &req) != nil {
					return
				}

				sum.Requests++
				// Đánh giá trên URL đã che (thứ AI thật nhìn thấy); kết luận áp cho block_target do server chọn.
				rec := decide(req.URL)
				sum.Verdicts[rec.Verdict]++
				batch = append(batch, verdictMsg(kafkaVerdictMsg{URL: req.Target, MatchType: req.MatchType,
					Verdict: rec.Verdict, Confidence: rec.Confidence, Reason: rec.Reason, Model: rec.Model,
					ExternalID: externalID(c.runID, rec.Model, req.Target), ReviewToken: req.Token}))

			case aibus.TopicReviewResults:
				var res kafkaResultMsg
				if json.Unmarshal(r.Value, &res) != nil {
					return
				}

				sum.Statuses[res.Status]++

				if out != nil {
					line, _ := json.Marshal(res)
					_, _ = out.Write(append(line, '\n'))
				}
			}
		})

		if err := send(batch); err != nil {
			return sum, err
		}
	}

	return sum, nil
}

func verdictMsg(v kafkaVerdictMsg) aibus.Message {
	b, _ := json.Marshal(v) // only strings and numbers: cannot fail
	return aibus.Message{Key: []byte(v.URL), Value: b}
}
