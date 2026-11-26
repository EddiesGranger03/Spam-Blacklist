package aibus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

type blinder struct{}

func (blinder) Blind(typ, mt, v string) []byte { return []byte(typ + "|" + mt + "|" + v) }

func TestTokens(t *testing.T) {
	tok := NewTokens(blinder{})
	s := tok.Sign("a.example/p", "prefix")

	if !tok.Valid(s, "a.example/p", "prefix") || tok.Valid(s, "a.example", "domain") || tok.Valid(s, "a.example/p", "exact") ||
		tok.Valid("zz", "a.example/p", "prefix") || (Tokens{}).Valid(s, "a.example/p", "prefix") {
		t.Fatal("token check is wrong")
	}
}

func brokers(t *testing.T) []string {
	t.Helper()

	b := os.Getenv("TEST_KAFKA_BROKERS")
	if b == "" {
		t.Skip("TEST_KAFKA_BROKERS not set")
	}

	return strings.Split(b, ",")
}

// Một lô lỗi phải được xử lý lại và KHÔNG commit: consumer mới của cùng group nhận lại đúng các tin chưa xử lý xong.
func TestConsumeRetriesAndCommitsOnlyAfterSuccess(t *testing.T) {
	bl := brokers(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	topic := fmt.Sprintf("test.consume.%d", time.Now().UnixNano())

	cl, err := kgo.NewClient(Plain(bl...).Opts()...)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	adm := kadm.NewClient(cl)
	if _, err := adm.CreateTopic(ctx, 1, -1, nil, topic); err != nil {
		t.Fatal(err)
	}
	defer adm.DeleteTopics(context.Background(), topic) //nolint:errcheck

	msgs := make([]Message, 5)
	for i := range msgs {
		msgs[i] = Message{Value: []byte(fmt.Sprint(i))}
	}

	if err := Publish(ctx, cl, topic, msgs); err != nil {
		t.Fatal(err)
	}

	group := topic + ".g"

	var (
		mu    sync.Mutex
		calls int
		seen  []string
	)

	// Lần 1 và 2 lỗi, lần 3 thành công.
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})

	go func() {
		defer close(done)
		Consume(run, log, Plain(bl...), group, topic, 100, func(_ context.Context, m []Message) error {
			mu.Lock()
			defer mu.Unlock()

			calls++
			if calls < 3 {
				return errors.New("db down")
			}

			for _, x := range m {
				seen = append(seen, string(x.Value))
			}

			stop()

			return nil
		})
	}()

	<-done

	if calls != 3 || strings.Join(seen, ",") != "0,1,2,3,4" {
		t.Fatalf("calls=%d seen=%v", calls, seen)
	}

	// Đã commit sau khi thành công: consumer mới của group không nhận lại tin cũ, chỉ tin mới.
	if err := Publish(ctx, cl, topic, []Message{{Value: []byte("5")}}); err != nil {
		t.Fatal(err)
	}

	got := make(chan string, 10)
	run2, stop2 := context.WithCancel(ctx)
	done2 := make(chan struct{})

	go func() {
		defer close(done2)
		Consume(run2, log, Plain(bl...), group, topic, 100, func(_ context.Context, m []Message) error {
			for _, x := range m {
				got <- string(x.Value)
			}

			stop2()

			return nil
		})
	}()

	<-done2

	if v := <-got; v != "5" || len(got) != 0 {
		t.Fatalf("after commit the group re-read old messages: first=%s rest=%d", v, len(got))
	}
}
