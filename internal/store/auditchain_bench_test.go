package store

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vsf/internal/model"
)

// TestAuditWriteThroughput đo thông lượng ghi entry đồng thời (mỗi entry ghi audit trong cùng transaction) trên
// Postgres thật. Chạy tay: AUDIT_BENCH=1 [AUDIT_BENCH_N=4000] [AUDIT_BENCH_WORKERS=16] [AUDIT_BENCH_SHARDS=8].
// Báo mục/s, độ trễ p50/p99 mỗi lần ghi, số kết nối trung bình/tối đa đang chờ advisory lock, và verify chuỗi sau cùng.
func TestAuditWriteThroughput(t *testing.T) {
	if os.Getenv("AUDIT_BENCH") == "" {
		t.Skip("set AUDIT_BENCH=1 to run the audit throughput benchmark")
	}

	base := newTestStore(t)
	ctx := context.Background()

	n := envInt("AUDIT_BENCH_N", 4000)
	workers := envInt("AUDIT_BENCH_WORKERS", 16)

	// Pool riêng cỡ PG_MAX_CONNS của production (16) + 1 kết nối cho bộ lấy mẫu.
	s, err := New(ctx, os.Getenv("TEST_DATABASE_URL"), "", workers+1)
	if err != nil {
		t.Fatal(err)
	}

	defer s.Close()
	s.sealer = base.sealer
	s.SetAuditKey(AuditKeyFrom("", "bench-secret"))
	s.SetAuditShards(envInt("AUDIT_BENCH_SHARDS", 1))

	actor := model.Actor{Email: "ai@bench", IP: "127.0.0.1"}

	var (
		next     atomic.Int64
		mu       sync.Mutex
		lat      []time.Duration
		failures atomic.Int64
		wg       sync.WaitGroup
	)

	// Bộ lấy mẫu: số backend đang chờ advisory lock.
	stop := make(chan struct{})
	var samples, waitSum, waitMax int64

	sampDone := make(chan struct{})

	go func() {
		defer close(sampDone)

		tk := time.NewTicker(20 * time.Millisecond)
		defer tk.Stop()

		for {
			select {
			case <-stop:
				return
			case <-tk.C:
				var w int64
				if err := base.write.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
					WHERE wait_event_type='Lock' AND wait_event='advisory'`).Scan(&w); err == nil {
					samples++
					waitSum += w
					waitMax = max(waitMax, w)
				}
			}
		}
	}()

	start := time.Now()

	for w := 0; w < workers; w++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			local := make([]time.Duration, 0, n/workers+1)

			for {
				i := next.Add(1)
				if i > int64(n) {
					break
				}

				k := mustKey(t, "phone", "exact", fmt.Sprintf("09%08d", i))
				t0 := time.Now()

				if _, err := s.CreateEntry(ctx, k, model.EntryInput{Category: "scam", RiskScore: 80, Source: "ai:bench"}, actor); err != nil {
					failures.Add(1)
					t.Errorf("create %d: %v", i, err)

					continue
				}

				local = append(local, time.Since(t0))
			}

			mu.Lock()
			lat = append(lat, local...)
			mu.Unlock()
		}()
	}

	wg.Wait()

	elapsed := time.Since(start)

	close(stop)
	<-sampDone

	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })

	pct := func(p float64) time.Duration {
		if len(lat) == 0 {
			return 0
		}

		return lat[int(float64(len(lat)-1)*p)]
	}

	avgWait := 0.0
	if samples > 0 {
		avgWait = float64(waitSum) / float64(samples)
	}

	t.Logf("shards=%d workers=%d n=%d ok=%d fail=%d elapsed=%s rate=%.0f/s p50=%s p99=%s advisory-waiters avg=%.1f max=%d",
		s.auditShards, workers, n, len(lat), failures.Load(), elapsed.Round(time.Millisecond),
		float64(len(lat))/elapsed.Seconds(), pct(0.5).Round(time.Microsecond), pct(0.99).Round(time.Microsecond), avgWait, waitMax)

	t0 := time.Now()

	res, err := s.VerifyAuditChain(ctx)
	if err != nil || !res.OK || res.Checked != int64(len(lat)) {
		t.Fatalf("chain must verify after concurrent writes: %+v err=%v (want checked=%d)", res, err, len(lat))
	}

	t.Logf("verify: %+v in %s", res, time.Since(t0).Round(time.Millisecond))
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}

	return def
}
