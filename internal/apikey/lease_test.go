package apikey

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"vsf/internal/model"
)

// leaseKeyID trả ID key ngẫu nhiên (khóa rl:*/quota:* trên Redis không đụng nhau giữa các lần chạy).
func leaseKeyID() int64 { return 2_000_000_000 + rand.Int63n(1_000_000_000) }

// redisTokens đọc số token còn trong bucket Redis của key id.
func redisTokens(t *testing.T, rdb *redis.Client, id int64) float64 {
	t.Helper()

	v, err := rdb.HGet(context.Background(), fmt.Sprintf("rl:key:%d", id), "tokens").Float64()
	if err != nil {
		t.Fatalf("read bucket: %v", err)
	}

	return v
}

// U2: nhiều Service (giả lập nhiều pod) dùng chung Redis, bắn liên tục ~1.5 s. Tổng số được nhận phải
// <= burst + rps*thời_gian + L*số_pod (sai số lease đã công bố), không bị bỏ đói, và số lệnh Redis ít hơn nhiều so với
// số request (trước U2: 1 lệnh/request).
func TestLeaseMultiPodSharedLimit(t *testing.T) {
	rdb := testRedis(t)
	cnt := &cmdCounter{}
	rdb.AddHook(cnt)

	const pods, rps = 4, 1000
	k := &model.APIKey{ID: leaseKeyID(), RPSLimit: rps}
	L := leaseSize(rps)

	svcs := make([]*Service, pods)
	for i := range svcs {
		svcs[i] = NewService(&fakeStore{keys: map[string]model.APIKey{}}, rdb, 100)
	}

	var admitted, total atomic.Int64

	start := time.Now()
	deadline := start.Add(1500 * time.Millisecond)

	var wg sync.WaitGroup

	for p := range pods {
		for range 4 {
			wg.Add(1)

			go func() {
				defer wg.Done()

				for time.Now().Before(deadline) {
					total.Add(1)

					if svcs[p].Allow(context.Background(), k, 1) == nil {
						admitted.Add(1)
					}
				}
			}()
		}
	}

	wg.Wait()

	elapsed := time.Since(start).Seconds()
	upper := float64(rps) + rps*elapsed + float64(L*pods)
	lower := rps * elapsed * 0.8

	t.Logf("pods=%d rps=%d L=%d elapsed=%.2fs requests=%d admitted=%d (upper %.0f) redis cmds=%d",
		pods, rps, L, elapsed, total.Load(), admitted.Load(), upper, cnt.n.Load())

	if a := float64(admitted.Load()); a > upper || a < lower {
		t.Fatalf("admitted %v, want within [%.0f, %.0f]", a, lower, upper)
	}

	// Mỗi lệnh thuê cấp tới L+1 token; từ chối được trả tại chỗ nhờ cận trên. Đòi giảm >= 5x so với số request.
	if c := cnt.n.Load(); c*5 > total.Load() {
		t.Fatalf("%d redis commands for %d requests: want >= 5x fewer", c, total.Load())
	}
}

// Lô lớn (n mục) trừ đúng n token; phần dư của lô dùng tại chỗ không gọi Redis; tổng không vượt burst.
func TestLeaseBatchDeductsExactly(t *testing.T) {
	rdb := testRedis(t)
	cnt := &cmdCounter{}
	rdb.AddHook(cnt)

	// rps 100 -> L = 10; max_batch 500 -> burst 500. Nạp lại 100 token/s (0.1/ms) nên dung sai theo thời gian nhỏ.
	k := &model.APIKey{ID: leaseKeyID(), RPSLimit: 100, MaxBatch: 500}
	a := NewService(&fakeStore{keys: map[string]model.APIKey{}}, rdb, 100)
	b := NewService(&fakeStore{keys: map[string]model.APIKey{}}, rdb, 100)
	ctx := context.Background()
	start := time.Now()

	if err := a.Allow(ctx, k, 200); err != nil {
		t.Fatal(err)
	}

	if got := redisTokens(t, rdb, k.ID); got < 289 || got > 291+100*time.Since(start).Seconds() {
		t.Fatalf("after batch 200 (+lease 10): redis has %.1f tokens, want ~290", got)
	}

	if err := b.Allow(ctx, k, 250); err != nil {
		t.Fatal(err)
	}

	before := cnt.n.Load()
	for i := range 10 {
		if err := a.Allow(ctx, k, 1); err != nil {
			t.Fatalf("leased token %d: %v", i, err)
		}
	}

	if cnt.n.Load() != before {
		t.Fatalf("leased tokens must be spent locally, got %d redis commands", cnt.n.Load()-before)
	}

	if time.Since(start) > 150*time.Millisecond {
		t.Skip("máy quá chậm: bucket nạp lại quá nhiều để kiểm tra từ chối")
	}

	// Redis còn ~30 token: batch 50 phải bị từ chối và không bị trừ gì.
	left := redisTokens(t, rdb, k.ID)
	if err := a.Allow(ctx, k, 50); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("batch 50 with ~%.0f tokens left: want ErrRateLimited, got %v", left, err)
	}

	if err := b.Allow(ctx, k, 20); err != nil {
		t.Fatalf("rejected batch must not consume, 20 should fit: %v", err)
	}
}

// Redis chết: fail-open nhưng có trần cục bộ = rps_limit/burst (không mở toang).
func TestLeaseRedisDownUsesLocalLimit(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 50 * time.Millisecond, MaxRetries: -1})
	defer rdb.Close()

	s := NewService(&fakeStore{keys: map[string]model.APIKey{}}, rdb, 100)
	k := &model.APIKey{ID: leaseKeyID(), RPSLimit: 1, MaxBatch: 10, DailyQuota: 1}

	allowed := 0
	start := time.Now()

	for range 40 {
		if s.Allow(context.Background(), k, 1) == nil {
			allowed++
		}
	}

	max := 10 + int(time.Since(start).Seconds()) + 1
	if allowed < 10 || allowed > max {
		t.Fatalf("redis down: %d allowed, want local cap 10..%d", allowed, max)
	}
}

// Quota ngày dùng chung giữa các pod: tổng được nhận đúng bằng quota, không vượt, rồi mọi pod trả ErrQuotaExceeded.
func TestLeaseDailyQuotaExactAcrossPods(t *testing.T) {
	rdb := testRedis(t)
	k := &model.APIKey{ID: leaseKeyID(), RPSLimit: 1_000_000, DailyQuota: 100}
	a := NewService(&fakeStore{keys: map[string]model.APIKey{}}, rdb, 100)
	b := NewService(&fakeStore{keys: map[string]model.APIKey{}}, rdb, 100)

	admitted := 0

	for i := range 300 {
		svc := a
		if i%2 == 1 {
			svc = b
		}

		switch err := svc.Allow(context.Background(), k, 1); {
		case err == nil:
			admitted++
		case !errors.Is(err, ErrQuotaExceeded):
			t.Fatalf("request %d: %v", i, err)
		}
	}

	if admitted != 100 {
		t.Fatalf("quota 100 across 2 pods: %d admitted", admitted)
	}

	used, _ := rdb.Get(context.Background(), fmt.Sprintf("quota:%d:%s", k.ID, time.Now().UTC().Format("20060102"))).Int64()
	if used != 100 {
		t.Fatalf("quota counter = %d, want 100", used)
	}
}

// Lô hết hạn chưa dùng được hoàn quota ở lần thuê sau, nên token "kẹt" ở một pod không làm mất quota vĩnh viễn.
func TestLeaseQuotaRefundOnExpiry(t *testing.T) {
	rdb := testRedis(t)
	k := &model.APIKey{ID: leaseKeyID(), RPSLimit: 100, DailyQuota: 10} // L = 10
	a := NewService(&fakeStore{keys: map[string]model.APIKey{}}, rdb, 100)
	b := NewService(&fakeStore{keys: map[string]model.APIKey{}}, rdb, 100)
	ctx := context.Background()

	if err := a.Allow(ctx, k, 1); err != nil { // a thuê cả 10 quota, dùng 1
		t.Fatal(err)
	}

	if err := b.Allow(ctx, k, 1); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("all quota leased by pod a: want ErrQuotaExceeded on b, got %v", err)
	}

	time.Sleep(leaseTTL + 100*time.Millisecond)

	if err := a.Allow(ctx, k, 1); err != nil { // lô cũ hết hạn: hoàn 9, thuê lại
		t.Fatalf("after expiry pod a should refund and re-lease: %v", err)
	}

	used, _ := rdb.Get(ctx, fmt.Sprintf("quota:%d:%s", k.ID, time.Now().UTC().Format("20060102"))).Int64()
	if used != 10 {
		t.Fatalf("quota counter = %d, want 10 (2 used + 8 leased)", used)
	}
}

// rps_limit < 10: không thuê lô (L = 0), mỗi request vẫn hỏi Redis — chính xác tuyệt đối như trước U2.
func TestLeaseSize(t *testing.T) {
	for _, c := range []struct{ rps, want int }{{1, 0}, {9, 0}, {10, 1}, {100, 10}, {500, 50}, {100_000, 50}} {
		if got := leaseSize(c.rps); got != c.want {
			t.Errorf("leaseSize(%d) = %d, want %d", c.rps, got, c.want)
		}
	}
}
