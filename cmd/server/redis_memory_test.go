package main

import "testing"

func TestRedisMemoryVerdict(t *testing.T) {
	cases := []struct {
		max    int64
		policy string
		ok     bool
	}{
		{0, "noeviction", false}, // mặc định của redis:7: đây là cấu hình đã bị OOM-kill
		{0, "allkeys-lru", false},
		{256 << 20, "noeviction", false},
		{256 << 20, "volatile-lru", false},
		{256 << 20, "allkeys-lru", true},
		{256 << 20, "allkeys-lfu", true},
	}

	for _, c := range cases {
		if got := redisMemoryVerdict(c.max, c.policy) == ""; got != c.ok {
			t.Errorf("maxmemory=%d policy=%s: ok=%v, want %v", c.max, c.policy, got, c.ok)
		}
	}
}
