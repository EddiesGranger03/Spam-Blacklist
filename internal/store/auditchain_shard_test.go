package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"vsf/internal/model"
)

// Integration tests cho chuỗi audit nhiều shard: cần TEST_DATABASE_URL (xem README); bỏ qua nếu không có.

func newShardedAuditStore(t *testing.T, shards int) *Store {
	t.Helper()

	s := newTestStore(t)
	s.SetAuditKey(AuditKeyFrom("", "shard-test-secret"))
	s.SetAuditShards(shards)

	return s
}

// writeAuditN ghi n dòng audit bằng `workers` goroutine song song.
func writeAuditN(t *testing.T, s *Store, n, workers int) {
	t.Helper()

	ctx := context.Background()
	jobs := make(chan int)

	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range jobs {
				if err := s.WriteAudit(ctx, model.Actor{Email: "w@x.io", IP: "127.0.0.1"}, "test.event", map[string]any{"n": i}); err != nil {
					t.Errorf("write %d: %v", i, err)
				}
			}
		}()
	}

	for i := 0; i < n; i++ {
		jobs <- i
	}

	close(jobs)
	wg.Wait()
}

func mustVerify(t *testing.T, s *Store) AuditVerifyResult {
	t.Helper()

	res, err := s.VerifyAuditChain(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	return res
}

// TestSetAuditShardsClamps: số shard ngoài khoảng bị kẹp về 1..MaxAuditShards; mặc định (0) là 1 chuỗi như cũ.
func TestSetAuditShardsClamps(t *testing.T) {
	var s Store
	if s.auditShardCount() != 1 {
		t.Fatalf("default must be one chain, got %d", s.auditShardCount())
	}

	for in, want := range map[int]int{-3: 1, 0: 1, 1: 1, 8: 8, MaxAuditShards: MaxAuditShards, 1000: MaxAuditShards} {
		s.SetAuditShards(in)

		if got := s.auditShardCount(); got != want {
			t.Errorf("SetAuditShards(%d) -> %d, want %d", in, got, want)
		}
	}
}

// TestAuditShardsConcurrentVerify: ghi song song lớn trên nhiều chuỗi, sau đó mọi chuỗi verify được, không mất dòng.
func TestAuditShardsConcurrentVerify(t *testing.T) {
	s := newShardedAuditStore(t, 8)
	ctx := context.Background()

	const n = 2000

	writeAuditN(t, s, n, 8)

	res := mustVerify(t, s)
	if !res.OK || res.Checked != n {
		t.Fatalf("concurrent sharded chain must verify with every row: %+v", res)
	}

	if res.Chains < 2 {
		t.Fatalf("concurrent writers should spread over several chains: %+v", res)
	}

	var rows int64
	if err := s.write.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE entry_hash IS NOT NULL`).Scan(&rows); err != nil {
		t.Fatal(err)
	}

	if rows != n {
		t.Fatalf("lost audit rows: %d hashed rows, want %d", rows, n)
	}
}

// TestAuditShardHoldsOneLock: một lần ghi audit chỉ giữ ĐÚNG một khóa chuỗi, kể cả khi một số chuỗi đang bận;
// khi mọi chuỗi bận, writer chờ (không ghi khi chưa có khóa) rồi hoàn tất sau khi chuỗi được nhả.
func TestAuditShardHoldsOneLock(t *testing.T) {
	const shards = 4

	s := newShardedAuditStore(t, shards)
	ctx := context.Background()

	advisoryHeld := func(tx pgx.Tx) int {
		var c int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_locks WHERE locktype='advisory' AND pid=pg_backend_pid()
			AND granted`).Scan(&c); err != nil {
			t.Fatal(err)
		}

		return c
	}

	// Chiếm chuỗi 0..2 bằng các transaction khác.
	var holders []pgx.Tx

	for i := 0; i < shards-1; i++ {
		h, err := s.write.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}

		defer h.Rollback(ctx) //nolint:errcheck

		if _, err := h.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, auditShardLockKey(i)); err != nil {
			t.Fatal(err)
		}

		holders = append(holders, h)
	}

	for round := 0; round < shards; round++ { // mọi vị trí bắt đầu của con trỏ xoay vòng
		tx, err := s.write.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}

		if err := s.writeAudit(ctx, tx, actor, "test.lock", 0, map[string]any{"r": round}); err != nil {
			t.Fatal(err)
		}

		if c := advisoryHeld(tx); c != 1 {
			t.Fatalf("round %d: audit write holds %d advisory locks, want 1", round, c)
		}

		var shard int
		if err := tx.QueryRow(ctx, `SELECT chain_shard FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&shard); err != nil {
			t.Fatal(err)
		}

		if shard != shards-1 {
			t.Fatalf("round %d: wrote to busy chain %d, only chain %d is free", round, shard, shards-1)
		}

		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Chiếm nốt chuỗi cuối: writer mới phải chờ; nhả các holder thì nó xong.
	last, err := s.write.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer last.Rollback(ctx) //nolint:errcheck

	if _, err := last.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, auditShardLockKey(shards-1)); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)

	go func() { done <- s.WriteAudit(ctx, actor, "test.wait", map[string]any{}) }()

	// Đợi tới khi writer thật sự chờ advisory lock (không ghi gì khi chưa có khóa).
	deadline := time.Now().Add(5 * time.Second)

	for {
		select {
		case err := <-done:
			t.Fatalf("writer must wait while every chain is locked, returned %v", err)
		default:
		}

		var waiting int
		if err := s.write.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE wait_event_type='Lock' AND wait_event='advisory' AND datname=current_database()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}

		if waiting > 0 {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("writer never waited on a chain lock")
		}

		time.Sleep(20 * time.Millisecond)
	}

	for _, h := range holders {
		_ = h.Rollback(ctx)
	}

	_ = last.Rollback(ctx)

	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if res := mustVerify(t, s); !res.OK || res.Checked != shards+1 {
		t.Fatalf("chain must verify: %+v", res)
	}
}

// TestAuditShardsDetectTampering: sửa, xóa, chèn, chuyển chuỗi và gỡ hash trong chuỗi nhiều shard đều bị phát hiện.
func TestAuditShardsDetectTampering(t *testing.T) {
	cases := map[string]string{
		"edit":   `UPDATE audit_logs SET detail='{"n": -1}' WHERE id=$1`,
		"delete": `DELETE FROM audit_logs WHERE id=$1`,
		// Chèn bản sao một dòng hợp lệ (cùng hash/prev) với id mới ngay sau nó: hash không khớp id mới, prev bị dùng hai lần.
		"insert": `INSERT INTO audit_logs(id, actor_id, actor_email, action, entry_id, detail, ip, created_at, prev_hash,
			entry_hash, chain_shard) SELECT $1 + 100000, actor_id, actor_email, action, entry_id, detail, ip, created_at,
			prev_hash, entry_hash, chain_shard FROM audit_logs WHERE id=$1`,
		"move":       `UPDATE audit_logs SET chain_shard = (chain_shard + 1) % 4 WHERE id=$1`,
		"strip-hash": `UPDATE audit_logs SET prev_hash=NULL, entry_hash=NULL WHERE id=$1`,
	}

	for name, q := range cases {
		t.Run(name, func(t *testing.T) {
			s := newShardedAuditStore(t, 4)
			ctx := context.Background()

			writeAuditN(t, s, 200, 4)

			if res := mustVerify(t, s); !res.OK {
				t.Fatalf("fresh chain must verify: %+v", res)
			}

			// Một dòng ở giữa của một chuỗi: có dòng trước và dòng sau trong cùng chuỗi.
			var target int64
			if err := s.write.QueryRow(ctx, `SELECT id FROM (SELECT id, chain_shard,
				row_number() OVER (PARTITION BY chain_shard ORDER BY id) AS rn,
				count(*) OVER (PARTITION BY chain_shard) AS cnt FROM audit_logs WHERE entry_hash IS NOT NULL) x
				WHERE rn = cnt/2 AND cnt >= 3 ORDER BY id LIMIT 1`).Scan(&target); err != nil {
				t.Fatal(err)
			}

			if _, err := s.write.Exec(ctx, q, target); err != nil {
				t.Fatal(err)
			}

			res := mustVerify(t, s)
			if res.OK || res.BrokenID == 0 {
				t.Fatalf("%s must be detected: %+v", name, res)
			}
		})
	}
}

// TestAuditShardKilledSession: backend bị kill khi đang giữ khóa chuỗi và đã ghi dòng audit chưa commit.
// Transaction rollback (dòng không tồn tại), khóa được nhả, ghi tiếp trên mọi chuỗi vẫn nối đúng.
func TestAuditShardKilledSession(t *testing.T) {
	s := newShardedAuditStore(t, 2)
	ctx := context.Background()

	writeAuditN(t, s, 20, 2)

	conn, err := s.write.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer conn.Release()

	var pid int32
	if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if err := s.writeAudit(ctx, tx, actor, "test.killed", 0, map[string]any{"doomed": true}); err != nil {
		t.Fatal(err)
	}

	var killed bool
	if err := s.write.QueryRow(ctx, `SELECT pg_terminate_backend($1)`, pid).Scan(&killed); err != nil || !killed {
		t.Fatalf("terminate backend: %v %v", killed, err)
	}

	if err := tx.Commit(ctx); err == nil {
		t.Fatal("commit on a killed session must fail")
	}

	conn.Conn().Close(ctx) //nolint:errcheck // kết nối đã chết; không trả về pool

	// Writer mới không bị kẹt khóa của session đã chết và tiếp tục nối được trên cả hai chuỗi.
	writeAuditN(t, s, 40, 4)

	var doomed int
	if err := s.write.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='test.killed'`).Scan(&doomed); err != nil {
		t.Fatal(err)
	}

	if doomed != 0 {
		t.Fatalf("uncommitted audit row survived the killed session")
	}

	if res := mustVerify(t, s); !res.OK || res.Checked != 60 {
		t.Fatalf("chain must verify after a killed writer: %+v", res)
	}
}

// legacyWriteAudit ghi một dòng y như bản trước khi có chain_shard (pod cũ khi rolling deploy): khóa 727275,
// prev = dòng có hash mới nhất của CẢ bảng, không ghi cột chain_shard (nhận mặc định 0).
func legacyWriteAudit(t *testing.T, s *Store) {
	t.Helper()

	ctx := context.Background()

	tx, err := s.write.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	defer tx.Rollback(ctx) //nolint:errcheck

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, auditLockID); err != nil {
		t.Fatal(err)
	}

	var prev []byte

	err = tx.QueryRow(ctx, `SELECT entry_hash FROM audit_logs WHERE entry_hash IS NOT NULL ORDER BY id DESC LIMIT 1`).Scan(&prev)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}

	var f auditFields

	if err := tx.QueryRow(ctx, `INSERT INTO audit_logs(actor_id, actor_email, action, entry_id, detail, ip)
		VALUES (NULL,'old@x.io','legacy.pod',NULL,'{}','127.0.0.1')
		RETURNING id, actor_id, actor_email, action, entry_id, detail::text, ip, created_at`).
		Scan(&f.ID, &f.ActorID, &f.ActorEmail, &f.Action, &f.EntryID, &f.Detail, &f.IP, &f.CreatedAt); err != nil {
		t.Fatal(err)
	}

	if _, err := tx.Exec(ctx, `UPDATE audit_logs SET prev_hash=$2, entry_hash=$3 WHERE id=$1`,
		f.ID, prev, auditHash(s.auditKey, prev, f)); err != nil {
		t.Fatal(err)
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// TestAuditShardsLegacyCompat: dữ liệu cũ (dòng chưa nối chuỗi + chuỗi đơn do bản cũ ghi) vẫn verify; với 1 shard
// (mặc định) bản cũ và bản mới ghi xen kẽ vẫn đúng; tăng lên nhiều shard sau đó thì chuỗi cũ thành chuỗi 0 và tiếp tục.
func TestAuditShardsLegacyCompat(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// Dòng ghi khi chưa bật khóa audit (trước migration 002): không có hash.
	if err := s.WriteAudit(ctx, actor, "legacy.unchained", map[string]any{}); err != nil {
		t.Fatal(err)
	}

	s.SetAuditKey(AuditKeyFrom("", "shard-test-secret"))

	// Rolling deploy với mặc định 1 chuỗi: pod cũ và pod mới ghi xen kẽ.
	for i := 0; i < 3; i++ {
		legacyWriteAudit(t, s)

		if err := s.WriteAudit(ctx, actor, "new.single", map[string]any{"i": i}); err != nil {
			t.Fatal(err)
		}
	}

	res := mustVerify(t, s)
	if !res.OK || res.Checked != 6 || res.Chains != 1 || res.Legacy < 1 {
		t.Fatalf("mixed old/new writers on one chain must verify: %+v", res)
	}

	// Sau khi mọi pod lên bản mới: bật nhiều chuỗi; chuỗi cũ tiếp tục là chuỗi 0.
	s.SetAuditShards(4)
	writeAuditN(t, s, 200, 4)

	res = mustVerify(t, s)
	if !res.OK || res.Checked != 206 || res.Chains < 2 {
		t.Fatalf("legacy chain + new shards must verify: %+v", res)
	}

	// Rủi ro đã ghi trong RUNBOOK: pod bản cũ còn chạy khi đã bật nhiều chuỗi sẽ nối sai và verify báo đứt.
	// Test giữ hành vi này để tài liệu không lệch khỏi thực tế (nếu sau này được xử lý, sửa test + RUNBOOK).
	// Giữ chuỗi 0 để dòng mới nhất chắc chắn nằm ở chuỗi khác.
	hold, err := s.write.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := hold.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, auditLockID); err != nil {
		t.Fatal(err)
	}

	if err := s.WriteAudit(ctx, actor, "new.sharded", map[string]any{}); err != nil {
		t.Fatal(err)
	}

	_ = hold.Rollback(ctx)

	legacyWriteAudit(t, s) // prev = dòng mới nhất (chuỗi != 0), nhưng dòng nhận chuỗi 0

	if res := mustVerify(t, s); res.OK {
		t.Fatalf("an old-version writer while shards > 1 is expected to break chain 0: %+v", res)
	}
}
