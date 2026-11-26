package store

import (
	"strconv"
	"testing"
)

// Regression test for finding F5 (docs/SCALE_TEST.md section 3): the snapshot leader's session-level advisory lock used
// the same key as the audit chain's transaction-level lock, so while a leader existed every audit write (login, entry
// edits) blocked. Every advisory key in the store must be distinct.
func TestAdvisoryLockKeysAreDistinct(t *testing.T) {
	const migrateLockID = 727274 // store.Migrate

	keys := map[string]int64{"migrate": migrateLockID, "audit": auditLockID, "snapshot leader": SnapshotLeaderLockID}

	// Chuỗi audit 0 dùng đúng khóa cũ; các chuỗi 1..MaxAuditShards-1 dùng khoảng riêng.
	if auditShardLockKey(0) != auditLockID {
		t.Errorf("audit shard 0 must keep the legacy lock key %d", auditLockID)
	}

	for i := 1; i < MaxAuditShards; i++ {
		keys["audit shard "+strconv.Itoa(i)] = auditShardLockKey(i)
	}
	seen := map[int64]string{}

	for name, k := range keys {
		if other, dup := seen[k]; dup {
			t.Errorf("advisory lock key %d is used by both %q and %q", k, other, name)
		}

		seen[k] = name
	}
}
