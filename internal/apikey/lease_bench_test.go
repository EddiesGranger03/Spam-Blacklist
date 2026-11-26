package apikey

import (
	"context"
	"math/rand"
	"sync/atomic"
	"testing"

	"github.com/redis/go-redis/v9"

	"vsf/internal/model"
)

// cmdCounter là hook go-redis đếm số lệnh thật sự gửi tới Redis (mỗi lệnh trong pipeline tính riêng).
type cmdCounter struct{ n atomic.Int64 }

func (c *cmdCounter) DialHook(next redis.DialHook) redis.DialHook { return next }

func (c *cmdCounter) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		c.n.Add(1)
		return next(ctx, cmd)
	}
}

func (c *cmdCounter) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		c.n.Add(int64(len(cmds)))
		return next(ctx, cmds)
	}
}

// benchAllow đo Allow song song trên Redis thật; báo ops/s và số lệnh Redis mỗi request (redis-cmds/op).
// Key có rps rất lớn để đo đường "được nhận" (không bị 429), quota tùy chọn.
func benchAllow(b *testing.B, rps int, quota int64) {
	rdb := testRedis(b)
	cnt := &cmdCounter{}
	rdb.AddHook(cnt)

	s := NewService(&fakeStore{keys: map[string]model.APIKey{}}, rdb, 100)
	k := &model.APIKey{ID: 3_000_000_000 + rand.Int63n(1_000_000_000), RPSLimit: rps, DailyQuota: quota}
	ctx := context.Background()

	var rejected atomic.Int64

	b.ResetTimer()
	cnt.n.Store(0)
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if s.Allow(ctx, k, 1) != nil {
				rejected.Add(1)
			}
		}
	})
	b.StopTimer()

	b.ReportMetric(float64(cnt.n.Load())/float64(b.N), "redis-cmds/op")
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "ops/s")
	b.ReportMetric(float64(rejected.Load())/float64(b.N), "rejected/op")
}

func BenchmarkAllowRedisNoQuota(b *testing.B)   { benchAllow(b, 1_000_000, 0) }
func BenchmarkAllowRedisWithQuota(b *testing.B) { benchAllow(b, 1_000_000, 1<<40) }
func BenchmarkAllowRedisRPS100(b *testing.B)    { benchAllow(b, 100_000, 0) }
