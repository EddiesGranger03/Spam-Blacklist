package aibus

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
)

// Kafka có đăng nhập + TLS + ACL (deploy/docker-compose.yml). Cần:
//
//	TEST_KAFKA_AUTH_BROKERS=localhost:9092 TEST_KAFKA_CA=deploy/kafka/certs/ca.pem
//	TEST_KAFKA_SERVER_PASSWORD=... TEST_KAFKA_AI_PASSWORD=...
func authConn(t *testing.T, user, pass string, tls bool) Conn {
	t.Helper()

	b := os.Getenv("TEST_KAFKA_AUTH_BROKERS")
	if b == "" {
		t.Skip("TEST_KAFKA_AUTH_BROKERS not set")
	}

	c, err := NewConn(Settings{Brokers: strings.Split(b, ","), SASLMechanism: "SCRAM-SHA-512", Username: user, Password: pass,
		TLS: tls, CAFile: os.Getenv("TEST_KAFKA_CA")})
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func produce(t *testing.T, c Conn, topic string) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cl, err := NewProducer(c, kgo.RetryTimeout(5*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	return Publish(ctx, cl, topic, []Message{{Value: []byte(`{"test":true}`)}})
}

func TestKafkaAuthAndACLs(t *testing.T) {
	server := authConn(t, "vsf-server", os.Getenv("TEST_KAFKA_SERVER_PASSWORD"), true)
	ai := authConn(t, "vsf-ai", os.Getenv("TEST_KAFKA_AI_PASSWORD"), true)

	if !server.Secure() {
		t.Fatal("conn with SCRAM and TLS must report Secure")
	}

	// Đúng tài khoản, đúng quyền.
	if err := produce(t, server, TopicCheckRequests); err != nil {
		t.Fatalf("server -> check.requests: %v", err)
	}

	if err := produce(t, ai, TopicReviewVerdicts); err != nil {
		t.Fatalf("ai -> url.review.verdicts: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := EnsureTopics(ctx, server); err != nil {
		t.Fatalf("server EnsureTopics: %v", err)
	}

	// AI không được giả làm server gửi link, không được ghi nhật ký.
	for _, topic := range []string{TopicReviewRequests, TopicCheckRequests, TopicReviewResults} {
		if err := produce(t, ai, topic); !errors.Is(err, kerr.TopicAuthorizationFailed) {
			t.Fatalf("ai -> %s must be denied, got %v", topic, err)
		}
	}

	// AI không được đọc nhật ký request.
	cl, err := kgo.NewClient(ai.Opts(kgo.ConsumerGroup("ai-acl-test"), kgo.ConsumeTopics(TopicCheckRequests))...)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
	defer pcancel()

	denied := false

	for !denied && pctx.Err() == nil {
		f := cl.PollFetches(pctx)
		f.EachError(func(_ string, _ int32, err error) {
			denied = denied || errors.Is(err, kerr.TopicAuthorizationFailed) || errors.Is(err, kerr.GroupAuthorizationFailed)
		})

		if len(f.Records()) > 0 {
			t.Fatal("ai read check.requests")
		}
	}

	if !denied {
		t.Fatal("ai consuming check.requests was not denied")
	}

	// Sai mật khẩu, hoặc không dùng TLS: không vào được.
	if err := produce(t, authConn(t, "vsf-ai", "wrong-password", true), TopicReviewVerdicts); err == nil {
		t.Fatal("wrong password accepted")
	}

	if err := produce(t, authConn(t, "vsf-server", os.Getenv("TEST_KAFKA_SERVER_PASSWORD"), false), TopicCheckRequests); err == nil {
		t.Fatal("connection without TLS accepted")
	}
}

func TestNewConnValidation(t *testing.T) {
	for _, s := range []Settings{
		{SASLMechanism: "SCRAM-SHA-512", Username: "u"},        // thiếu mật khẩu
		{Username: "u", Password: "p"},                         // có mật khẩu mà không có cơ chế
		{SASLMechanism: "PLAIN", Username: "u", Password: "p"}, // PLAIN không TLS
		{SASLMechanism: "MD5", Username: "u", Password: "p"},   // cơ chế lạ
		{TLS: true, CAFile: "does-not-exist.pem"},              // CA không có
	} {
		if _, err := NewConn(s); err == nil {
			t.Errorf("%+v accepted", s)
		} else if strings.Contains(err.Error(), "p\"") {
			t.Errorf("error leaks the password: %v", err)
		}
	}

	if c, err := NewConn(Settings{SASLMechanism: "SCRAM-SHA-512", Username: "u", Password: "p", TLS: true}); err != nil || !c.Secure() {
		t.Fatalf("valid settings: %v", err)
	}
}
