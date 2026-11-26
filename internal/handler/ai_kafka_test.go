package handler

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"vsf/internal/aibus"
	"vsf/internal/config"
)

// testBlinder: HMAC cố định, đủ để ký và kiểm token trong test.
type testBlinder struct{}

func (testBlinder) Blind(typ, mt, v string) []byte {
	m := hmac.New(sha256.New, []byte("test-pepper"))
	m.Write([]byte(typ + "\x00" + mt + "\x00" + v))

	return m.Sum(nil)
}

// kafkaTestSealer cho Recorder: "niêm phong" bằng cách đảo byte (đủ để kiểm giá trị rõ không đi qua Kafka/DB).
type kafkaTestSealer struct{ testBlinder }

func (kafkaTestSealer) Seal(p, _ string) ([]byte, error) {
	b := []byte(p)
	for i := range b {
		b[i] ^= 0xA5
	}

	return b, nil
}

func (kafkaTestSealer) Version() int16 { return 1 }

type capturePublisher struct {
	mu   sync.Mutex
	msgs []aibus.Message
	fail int // số lần đầu trả lỗi
}

func (c *capturePublisher) Publish(_ context.Context, msgs []aibus.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.fail > 0 {
		c.fail--
		return context.DeadlineExceeded
	}

	c.msgs = append(c.msgs, msgs...)

	return nil
}

func (e *aiE2E) aiKeyID(t *testing.T) int64 {
	t.Helper()

	keys, err := e.a.st.ListAPIKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	for _, k := range keys {
		if k.Name == e.aiName {
			return k.ID
		}
	}

	t.Fatal("ai key not found")

	return 0
}

func verdictJSON(t *testing.T, v map[string]any) aibus.Message {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return aibus.Message{Value: b, Partition: 1, Offset: 7}
}

// Kết luận của AI qua Kafka: cùng luật với HTTP, token chống đổi mục tiêu, key bị thu hồi thì không ghi gì, và HTTP
// cho AI tắt khi AI_TRANSPORT=kafka.
func TestAIVerdictsOverKafka(t *testing.T) {
	e := newAIE2E(t)
	pub := &capturePublisher{fail: 1} // lần gửi kết quả đầu lỗi: phải thử lại, không xử lý lại kết luận
	tok := aibus.NewTokens(testBlinder{})

	e.a.h.Cfg.AITransport = config.AITransportKafka
	e.a.h.Cfg.AIKafkaAPIKeyID = e.aiKeyID(t)
	e.a.h.AIResults = pub
	e.a.h.ReviewTokens = tok

	tag := strings.ToLower(uniq("kv"))
	target := "scam-" + tag + ".example/nhanqua"
	direct := "direct-" + tag + ".example"

	msgs := []aibus.Message{
		verdictJSON(t, map[string]any{"url": target, "match_type": "prefix", "verdict": "scam", "confidence": 0.9,
			"external_id": "k1-" + tag, "review_token": tok.Sign(target, "prefix")}),
		// Token của target nhưng đổi sang chặn cả domain google.com: phải bị từ chối.
		verdictJSON(t, map[string]any{"url": "google.com", "match_type": "domain", "verdict": "phishing", "confidence": 0.99,
			"external_id": "k2-" + tag, "review_token": tok.Sign(target, "prefix")}),
		verdictJSON(t, map[string]any{"url": direct, "verdict": "malware", "confidence": 0.8, "external_id": "k3-" + tag}),
		{Value: []byte(`{"url":"x.example","verdict":"scam","confidence":0.9,"extra":1}`), Partition: 1, Offset: 9},
		// Token hợp lệ cho trang gốc của dịch vụ dùng chung: chỉ báo admin, không chặn.
		verdictJSON(t, map[string]any{"url": "github.io", "match_type": "domain", "verdict": "scam", "confidence": 0.9,
			"external_id": "k5-" + tag, "review_token": tok.Sign("github.io", "domain")}),
	}

	if err := e.a.h.ProcessAIKafka(context.Background(), msgs); err != nil {
		t.Fatal(err)
	}

	type res struct {
		Status, Reason, ReviewToken string
		Offset                      int64 `json:"verdict_offset"`
	}

	got := make([]res, len(pub.msgs))
	for i, m := range pub.msgs {
		if err := json.Unmarshal(m.Value, &got[i]); err != nil {
			t.Fatal(err)
		}
	}

	if len(got) != 5 || got[0].Status != aiResultCreated || got[1].Status != aiResultInvalid ||
		!strings.Contains(got[1].Reason, "review_token") || got[2].Status != aiResultCreated ||
		got[3].Status != aiResultInvalid || got[3].Offset != 9 || got[4].Status != aiResultSkipped {
		t.Fatalf("results: %+v", got)
	}

	if bl, _ := e.checkURL(t, "", "https://"+target+"/x?y=1"); !bl {
		t.Fatal("target not blocked")
	}

	if bl, _ := e.checkURL(t, "", "https://google.com/"); bl {
		t.Fatal("forged token blocked google.com")
	}

	// Gửi lại cùng lô (Kafka giao lại): không tạo gì thêm.
	pub.msgs = nil
	if err := e.a.h.ProcessAIKafka(context.Background(), msgs[:1]); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(pub.msgs[0].Value), `"status":"skipped"`) {
		t.Fatalf("redelivery: %s", pub.msgs[0].Value)
	}

	// HTTP cho AI đã tắt.
	if code, _, _ := e.post(t, e.aiKey, items(map[string]any{"url": "a.example", "verdict": "scam", "confidence": 0.5})); code != http.StatusGone {
		t.Fatalf("POST /v1/ai/verdicts in kafka mode: %d", code)
	}

	// Thu hồi key đại diện cho AI: kết luận sau đó không được ghi.
	if _, err := e.a.pool.Exec(context.Background(), `UPDATE api_keys SET status='revoked' WHERE id=$1`, e.a.h.Cfg.AIKafkaAPIKeyID); err != nil {
		t.Fatal(err)
	}

	pub.msgs = nil
	late := "late-" + tag + ".example"

	if err := e.a.h.ProcessAIKafka(context.Background(), []aibus.Message{verdictJSON(t, map[string]any{"url": late,
		"verdict": "scam", "confidence": 0.9})}); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(pub.msgs[0].Value), "revoked") {
		t.Fatalf("revoked key: %s", pub.msgs[0].Value)
	}

	if bl, _ := e.checkURL(t, "", "https://"+late+"/"); bl {
		t.Fatal("revoked AI key still wrote")
	}

}

// Nhật ký request trên Kafka thật (TEST_KAFKA_BROKERS): check -> topic -> Postgres; giá trị không bao giờ ở dạng rõ.
func TestRequestLogOverKafka(t *testing.T) {
	brokers := os.Getenv("TEST_KAFKA_BROKERS")
	if brokers == "" {
		t.Skip("TEST_KAFKA_BROKERS not set")
	}

	e := newAIE2E(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	bl := strings.Split(brokers, ",")

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := aibus.EnsureTopics(ctx, aibus.Plain(bl...)); err != nil {
		t.Fatal(err)
	}

	rec, err := aibus.NewRecorder(aibus.Plain(bl...), kafkaTestSealer{}, 1000, aibus.SpoolConfig{Dir: t.TempDir(), MaxBytes: 1 << 20}, log)
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()

	e.a.h.RequestLog = rec

	var wg sync.WaitGroup

	wg.Add(2)

	go func() { defer wg.Done(); rec.Run(ctx) }()
	go func() { defer wg.Done(); aibus.RunRequestLog(ctx, log, aibus.Plain(bl...), e.a.st, 7) }()

	defer func() { cancel(); wg.Wait() }()

	checkKeyID := int64(0)

	keys, _ := e.a.st.ListAPIKeys(context.Background())
	for _, k := range keys {
		if strings.HasPrefix(e.checkKey, "vsf_"+k.Prefix) {
			checkKeyID = k.ID
		}
	}

	tag := strings.ToLower(uniq("rl"))
	secret := "SECRET" + tag
	e.check(t, "https://shop-"+tag+".example/p?token="+secret)
	if r := e.a.anon().do("GET", "/v1/check?type=phone&value=0901234567", nil, map[string]string{"X-API-Key": e.checkKey}); r.Code != 200 {
		t.Fatalf("phone check: %d", r.Code)
	}

	var n, leaked int

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if err := e.a.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE position($2::bytea IN value_enc) > 0)
			FROM check_requests WHERE api_key_id = $1`, checkKeyID, []byte(secret)).Scan(&n, &leaked); err != nil {
			t.Fatal(err)
		}

		if n >= 2 {
			break
		}

		time.Sleep(200 * time.Millisecond)
	}

	if n < 2 || leaked != 0 {
		t.Fatalf("request log rows for key %d: %d (leaked %d)", checkKeyID, n, leaked)
	}

	var blindOK bool
	if err := e.a.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM check_requests WHERE value_blind = $1)`,
		testBlinder{}.Blind("phone", "exact", "+84901234567")).Scan(&blindOK); err != nil || !blindOK {
		t.Fatalf("phone row not found by its blind index: %v %v", blindOK, err)
	}
}
