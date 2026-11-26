package main

// U1 (docs/SCALE_TEST.md 6.6): Redis không đặt maxmemory sẽ phình tới khi bị OOM-kill (đã gặp: 128 MB container, ~16
// phút ở ~12k rps); maxmemory với policy noeviction thì từ chối ghi. Cả hai đều khiến rate limit và quota FAIL-OPEN
// (apikey: lỗi Redis = cho qua, đếm vsf_ratelimit_backend_errors_total / vsf_quota_backend_errors_total).
// Kiểm tra lúc khởi động để cấu hình thiếu hiện rõ trong log và metric thay vì chờ sự cố.

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/redis/go-redis/v9"
)

var redisEvictionOK = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "vsf_redis_eviction_configured",
	Help: "1 if Redis has maxmemory set with an allkeys-* eviction policy, 0 if not (OOM-kill or fail-open risk), " +
		"-1 if the config could not be read (CONFIG disabled, e.g. managed Redis: check it there)."})

// redisMemoryVerdict: "" nếu cấu hình ổn, ngược lại là lý do cảnh báo.
func redisMemoryVerdict(maxmemory int64, policy string) string {
	switch {
	case maxmemory <= 0:
		return "maxmemory is not set: Redis grows until the OOM killer stops it, then rate limits and quotas fail open"
	case policy == "noeviction":
		return "maxmemory-policy=noeviction: when Redis is full every write fails and rate limits and quotas fail open"
	case !strings.HasPrefix(policy, "allkeys-"):
		return "maxmemory-policy=" + policy + ": keys without a TTL cannot be evicted; use allkeys-lru"
	}

	return ""
}

// checkRedisMemory đọc maxmemory/maxmemory-policy và cảnh báo nếu thiếu. Không bao giờ làm hỏng khởi động.
func checkRedisMemory(ctx context.Context, rdb *redis.Client, log *slog.Logger) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	vals, err := rdb.ConfigGet(cctx, "maxmemory*").Result()
	if err != nil {
		redisEvictionOK.Set(-1)
		log.Warn("cannot read redis maxmemory config; make sure maxmemory and maxmemory-policy=allkeys-lru are set (docs/RUNBOOK.md)",
			"err", err)

		return
	}

	maxmem, _ := strconv.ParseInt(vals["maxmemory"], 10, 64)
	policy := vals["maxmemory-policy"]

	if why := redisMemoryVerdict(maxmem, policy); why != "" {
		redisEvictionOK.Set(0)
		log.Warn("redis memory misconfigured: "+why+" (docs/RUNBOOK.md, Redis production)", "maxmemory", maxmem, "policy", policy)

		return
	}

	redisEvictionOK.Set(1)
	log.Info("redis memory limit", "maxmemory", maxmem, "policy", policy)
}
