package urlreview

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"vsf/internal/model"
	"vsf/internal/normalize"
	"vsf/internal/store"
	"vsf/internal/urlrisk"
)

func TestMask(t *testing.T) {
	long := strings.Repeat("k", 41)

	for in, want := range map[string]struct {
		masked, target string
		mt             normalize.MatchType
	}{
		"a.test":                            {"a.test", "a.test", normalize.MatchDomain},
		"a.test/p/q":                        {"a.test/p/q", "a.test/p/q", normalize.MatchPrefix},
		"a.test:8443":                       {"a.test:8443", "a.test:8443", normalize.MatchPrefix},
		"a.test/p?token=abc123":             {"a.test/p?token=***", "a.test/p", normalize.MatchExact},
		"a.test?e=a%40b.com&x=&bare-secret": {"a.test?e=***&x=&***", "a.test", normalize.MatchExact},
		"a.test/r?url=https%3A%2F%2Fuser%3Apw%40evil.example%2Fx%3Ft%3Dsecret": {
			"a.test/r?url=link:evil.example", "a.test/r", normalize.MatchExact},
		"a.test/r?u=%2F%2Fevil.example%2Fx": {"a.test/r?u=link:evil.example", "a.test/r", normalize.MatchExact},
		"a.test/r?q=evil.example":           {"a.test/r?q=***", "a.test/r", normalize.MatchExact},
		"a.test/r?u=http%3A%2F%2F%25%25":    {"a.test/r?u=***", "a.test/r", normalize.MatchExact},
		"a.test?" + long + "=v":             {"a.test?***=***", "a.test", normalize.MatchExact},
		"a.test" + strings.Repeat("/s", 20): {"a.test" + strings.Repeat("/s", 20), "a.test" + strings.Repeat("/s", 20), normalize.MatchExact},
	} {
		m, target, mt := Mask(in)
		if m != want.masked || target != want.target || mt != want.mt {
			t.Errorf("%s -> %q %q %s, want %q %q %s", in, m, target, mt, want.masked, want.target, want.mt)
		}

		// The block target must always be accepted as an entry.
		if _, err := normalize.NormalizeEntry(normalize.TypeURL, mt, target, "VN"); err != nil {
			t.Errorf("%s: target %q (%s) is not a valid entry: %v", in, target, mt, err)
		}
	}
}

type fakeStore struct {
	mu      sync.Mutex
	entries []model.Entry
	written []store.ReviewItem
	writes  int
	err     error
	block   chan struct{}
}

func (f *fakeStore) FindMatches(context.Context, []normalize.Key) ([]model.Entry, error) {
	return f.entries, nil
}

func (f *fakeStore) EnqueueReviews(_ context.Context, items []store.ReviewItem, _ time.Duration) error {
	if f.block != nil {
		<-f.block
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.err != nil {
		return f.err
	}

	f.writes++
	f.written = append(f.written, items...)

	return nil
}

func (f *fakeStore) PurgeReviews(context.Context, int) (int64, error) { return 0, nil }

func (f *fakeStore) snapshot() ([]store.ReviewItem, int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]store.ReviewItem(nil), f.written...), f.writes
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func dangerous() urlrisk.Assessment {
	return urlrisk.Assessment{Level: urlrisk.Dangerous, Score: 0.8, Signals: []urlrisk.Signal{{Name: "exec_path:.exe", Weight: 0.8}}}
}

// Repeats and links that differ only in parameter values become one row; listed URLs are not sent.
func TestBatchMergesAndSkipsListed(t *testing.T) {
	f := &fakeStore{entries: []model.Entry{
		{MatchType: "domain", Value: "listed.test", Status: model.StatusBlacklist},
		{MatchType: "domain", Value: "white.test", Status: model.StatusWhitelist},
		{MatchType: "exact", Value: "redirect.test/r", Status: model.StatusWhitelist},
	}}
	q := New(f, quiet, Config{Flush: time.Hour})

	for _, u := range []string{
		"bad.test/x?t=1", "bad.test/x?t=1", "bad.test/x?t=2",
		"listed.test/a", "sub.white.test/a",
		"redirect.test/r?to=evil", // exact whitelist without query must NOT cover a query (open redirect)
	} {
		q.Offer(u, dangerous())
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() { defer close(done); q.Run(ctx) }()

	for len(q.ch)+len(q.urgent) > 0 {
		time.Sleep(time.Millisecond)
	}

	cancel() // Run writes what it holds before returning
	<-done

	got, writes := f.snapshot()
	if writes != 1 || len(got) != 2 {
		t.Fatalf("writes=%d items=%+v", writes, got)
	}

	if got[0].URL != "bad.test/x?t=***" || got[0].Hits != 3 || got[0].Target != "bad.test/x" || got[0].MatchType != "exact" ||
		got[0].Level != 2 || len(got[0].Reasons) != 1 {
		t.Errorf("merged item = %+v", got[0])
	}

	if got[1].URL != "redirect.test/r?to=***" {
		t.Errorf("second item = %+v", got[1])
	}
}

// Offer must return at once even when the writer is stuck and the buffer is full.
func TestOfferNeverBlocks(t *testing.T) {
	f := &fakeStore{block: make(chan struct{})}
	q := New(f, quiet, Config{Buffer: 10, Batch: 1, Flush: time.Millisecond})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() { defer close(done); q.Run(ctx) }()

	start := time.Now()
	for i := range 100_000 {
		q.Offer("bad.test/"+strings.Repeat("a", i%50), dangerous())
	}

	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("100k offers took %s", d)
	}

	cancel()
	close(f.block)
	<-done
}

func TestOfferSelectsByLevelAndSample(t *testing.T) {
	clean := urlrisk.Assessment{}

	q := New(&fakeStore{}, quiet, Config{Buffer: 100_000})
	q.Offer("a.test", clean)
	q.Offer("b.test", urlrisk.Assessment{Trusted: true, Level: urlrisk.Dangerous})

	if len(q.ch)+len(q.urgent) != 0 {
		t.Fatal("without sampling a clean or trusted URL must not be queued")
	}

	q = New(&fakeStore{}, quiet, Config{Buffer: 100_000, SampleRate: 0.01})
	for i := range 50_000 {
		q.Offer("site"+string(rune('a'+i%26))+strings.Repeat("x", i/26%97)+"-"+time.Duration(i).String()+".test", clean)
	}

	if n := len(q.ch); n < 300 || n > 700 {
		t.Fatalf("1%% sample of 50000 picked %d", n)
	}

	// The same URL is always sampled the same way.
	before := len(q.ch)
	for range 1000 {
		q.Offer("popular.example", clean)
	}

	if d := len(q.ch) - before; d != 0 && d != 1000 {
		t.Fatalf("sampling depends on more than the URL: %d", d)
	}
}

// Whatever the traffic, one write of at most Batch URLs per Flush, and dangerous URLs go first.
func TestWriteRateIsBoundedAndDangerousFirst(t *testing.T) {
	f := &fakeStore{}
	q := New(f, quiet, Config{Buffer: 1000, Batch: 5, Flush: 60 * time.Millisecond})

	for i := range 500 {
		q.Offer("weak.test/"+time.Duration(i).String(), urlrisk.Assessment{Level: urlrisk.Suspicious, Score: 0.3})
	}

	for i := range 5 {
		q.Offer("bad.test/"+time.Duration(i).String(), dangerous())
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() { defer close(done); q.Run(ctx) }()

	time.Sleep(200 * time.Millisecond)

	got, writes := f.snapshot()
	if writes < 1 || writes > 4 || len(got) > writes*5 {
		t.Fatalf("writes=%d rows=%d in 200 ms with one write of 5 per 60 ms", writes, len(got))
	}

	for _, it := range got[:5] {
		if it.Level != int(urlrisk.Dangerous) {
			t.Fatalf("first write must hold the dangerous URLs: %+v", got[:5])
		}
	}

	cancel()
	<-done
}

func TestWriteErrorDropsBatchAndKeepsRunning(t *testing.T) {
	f := &fakeStore{err: errors.New("db down")}
	q := New(f, quiet, Config{Batch: 1, Flush: time.Millisecond})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() { defer close(done); q.Run(ctx) }()

	q.Offer("bad.test/1", dangerous())
	time.Sleep(50 * time.Millisecond)

	f.mu.Lock()
	f.err = nil
	f.mu.Unlock()

	q.Offer("bad.test/2", dangerous())
	deadline := time.Now().Add(2 * time.Second)

	for {
		if got, _ := f.snapshot(); len(got) == 1 && got[0].URL == "bad.test/2" {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("queue stopped after a write error")
		}

		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	<-done
}
