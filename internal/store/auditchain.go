package store

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"vsf/internal/model"
)

// auditLockID tuần tự hóa việc ghi vào chuỗi audit 0 (chuỗi gốc, cũng là chuỗi duy nhất khi chỉ có 1 shard) để chuỗi có
// thứ tự duy nhất, không có khoảng trống. Giữ nguyên giá trị cũ: pod chạy bản trước vẫn loại trừ lẫn nhau với chuỗi 0.
const auditLockID = 727275

// auditShardLockBase + k là khóa của chuỗi k (k >= 1). Khoảng này không trùng khóa nào khác (727274 Migrate,
// 727276 snapshot leader); TestAdvisoryLockKeysAreDistinct kiểm tra.
const auditShardLockBase int64 = 7272750000

// MaxAuditShards giới hạn số chuỗi audit song song (nhiều hơn không có ích: số writer đồng thời đã bị pool chặn).
const MaxAuditShards = 64

// auditShardLockKey trả về khóa advisory của chuỗi shard.
func auditShardLockKey(shard int) int64 {
	if shard == 0 {
		return auditLockID
	}

	return auditShardLockBase + int64(shard)
}

// auditShardCursor xoay vòng shard bắt đầu thử khóa, để các writer tản đều trên các chuỗi.
var auditShardCursor atomic.Uint64

// AuditKeyFrom trả về khóa HMAC cho chuỗi audit: khóa riêng nếu được cấu hình,
// nếu không thì khóa dẫn xuất từ session secret.
func AuditKeyFrom(auditKey, sessionSecret string) []byte {
	if auditKey != "" {
		return []byte(auditKey)
	}

	sum := sha256.Sum256([]byte("vsf-audit-chain-v1|" + sessionSecret))
	return sum[:]
}

// SetAuditKey bật nối chuỗi hash cho các dòng audit được ghi từ thời điểm này.
func (s *Store) SetAuditKey(key []byte) { s.auditKey = key }

// SetAuditShards đặt số chuỗi hash audit song song (1..MaxAuditShards; ngoài khoảng thì bị kẹp lại).
//
// Mỗi chuỗi có khóa advisory riêng, nên tối đa n transaction ghi audit chạy song song thay vì xếp hàng sau một khóa.
// Chỉ bật n > 1 khi MỌI pod đã chạy bản có cột chain_shard: pod bản cũ lấy hash trước là dòng mới nhất của cả bảng,
// nên khi có nhiều chuỗi nó sẽ nối sai và VerifyAuditChain báo đứt chuỗi 0.
func (s *Store) SetAuditShards(n int) { s.auditShards = min(max(n, 1), MaxAuditShards) }

// auditShardCount trả về số chuỗi đang dùng (mặc định 1 = hành vi cũ).
func (s *Store) auditShardCount() int { return min(max(s.auditShards, 1), MaxAuditShards) }

// lockAuditShard chọn và khóa (tới hết transaction) một chuỗi audit, trả về số thứ tự chuỗi.
// Thử khóa không chờ lần lượt từ một shard xoay vòng trong MỘT câu lệnh; chỉ khi mọi chuỗi đều bận mới chờ chuỗi đầu.
func (s *Store) lockAuditShard(ctx context.Context, tx pgx.Tx) (int, error) {
	n := s.auditShardCount()
	if n == 1 {
		_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, auditLockID)
		return 0, err
	}

	start := int(auditShardCursor.Add(1) % uint64(n)) // #nosec G115 -- n trong 2..MaxAuditShards nên kết quả < n

	keys := make([]int64, n)
	for i := range keys {
		keys[i] = auditShardLockKey((start + i) % n)
	}

	// Function Scan -> Filter -> Limit: Postgres xét từng phần tử theo thứ tự mảng và dừng ở khóa đầu tiên lấy được,
	// nên chỉ giữ đúng một khóa (TestAuditShardsConcurrentVerify kiểm tra qua pg_locks).
	var key int64

	err := tx.QueryRow(ctx, `SELECT k FROM unnest($1::bigint[]) AS k WHERE pg_try_advisory_xact_lock(k) LIMIT 1`,
		keys).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		key = keys[0]
		_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, key)
	}

	if err != nil {
		return 0, err
	}

	if key == auditLockID {
		return 0, nil
	}

	return int(key - auditShardLockBase), nil
}

type auditFields struct {
	ID         int64
	ActorID    *int64
	ActorEmail string
	Action     string
	EntryID    *int64
	Detail     string // jsonb rendered as text, exactly as stored
	IP         string
	CreatedAt  time.Time
}

// optInt chuyển con trỏ số nguyên thành chuỗi byte để đưa vào hash audit (nil thì ghi dấu '-').
func optInt(v *int64) []byte {
	if v == nil {
		return []byte("-")
	}

	return []byte(strconv.FormatInt(*v, 10))
}

// auditHash là HMAC-SHA256 trên prev và mọi trường. Mỗi phần được đặt độ dài trước
// để ranh giới giữa các trường không thể bị dịch chuyển nhằm tạo va chạm giả.
func auditHash(key, prev []byte, f auditFields) []byte {
	m := hmac.New(sha256.New, key)

	part := func(b []byte) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		m.Write(n[:])
		m.Write(b)
	}

	part(prev)
	part([]byte(strconv.FormatInt(f.ID, 10)))
	part(optInt(f.ActorID))
	part([]byte(f.ActorEmail))
	part([]byte(f.Action))
	part(optInt(f.EntryID))
	part([]byte(f.Detail))
	part([]byte(f.IP))
	part([]byte(strconv.FormatInt(f.CreatedAt.UnixMicro(), 10)))

	return m.Sum(nil)
}

// writeAudit ghi một dòng audit trong transaction đã cho, có nối chuỗi hash nếu đã bật khóa audit.
func (s *Store) writeAudit(ctx context.Context, tx pgx.Tx, a model.Actor, action string, entryID int64, detail any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}

	var eid, aid any

	if entryID != 0 {
		eid = entryID
	}

	if a.ID != 0 {
		aid = a.ID
	}

	if len(s.auditKey) == 0 {
		_, err = tx.Exec(ctx, `INSERT INTO audit_logs(actor_id, actor_email, action, entry_id, detail, ip)
			VALUES ($1,$2,$3,$4,$5,$6)`, aid, a.Email, action, eid, raw, a.IP)
		return err
	}

	shard, err := s.lockAuditShard(ctx, tx)
	if err != nil {
		return err
	}

	// Câu lệnh riêng SAU khi có khóa: ở READ COMMITTED, snapshot mới thấy dòng cuối mà writer trước của chuỗi vừa commit.
	// Trong một chuỗi, id tăng đúng theo thứ tự commit vì nextval chạy sau khi đã giữ khóa của chuỗi.
	var prev []byte

	err = tx.QueryRow(ctx, `SELECT entry_hash FROM audit_logs WHERE chain_shard=$1 AND entry_hash IS NOT NULL
		ORDER BY id DESC LIMIT 1`, shard).Scan(&prev)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	var f auditFields

	err = tx.QueryRow(ctx, `INSERT INTO audit_logs(actor_id, actor_email, action, entry_id, detail, ip, chain_shard)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		RETURNING id, actor_id, actor_email, action, entry_id, detail::text, ip, created_at`,
		aid, a.Email, action, eid, raw, a.IP, shard).
		Scan(&f.ID, &f.ActorID, &f.ActorEmail, &f.Action, &f.EntryID, &f.Detail, &f.IP, &f.CreatedAt)
	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, `UPDATE audit_logs SET prev_hash=$2, entry_hash=$3 WHERE id=$1`,
		f.ID, prev, auditHash(s.auditKey, prev, f))

	return err
}

// AuditVerifyResult là kết quả khi duyệt toàn bộ chuỗi audit.
type AuditVerifyResult struct {
	OK       bool   `json:"ok"`
	Checked  int64  `json:"checked"`   // rows whose hash verified
	Legacy   int64  `json:"legacy"`    // rows written before chaining was enabled
	Chains   int    `json:"chains"`    // hash chains (shards) seen
	BrokenID int64  `json:"broken_id"` // first bad row, 0 when OK
	Reason   string `json:"reason,omitempty"`
}

// VerifyAuditChain tính lại mọi hash theo thứ tự id, riêng cho từng chuỗi (chain_shard). Hàm phát hiện dòng bị sửa,
// dòng bị xóa, chèn hoặc chuyển sang chuỗi khác ở giữa chuỗi, và hash bị gỡ bỏ.
// Việc cắt bớt ở cuối mỗi chuỗi không thể phát hiện chỉ bằng chuỗi hash.
func (s *Store) VerifyAuditChain(ctx context.Context) (AuditVerifyResult, error) {
	if len(s.auditKey) == 0 {
		return AuditVerifyResult{}, errors.New("audit key is not configured")
	}

	rows, err := s.write.Query(ctx, `SELECT id, actor_id, actor_email, action, entry_id, detail::text, ip, created_at,
		prev_hash, entry_hash, chain_shard FROM audit_logs ORDER BY id`)
	if err != nil {
		return AuditVerifyResult{}, err
	}

	defer rows.Close()

	res := AuditVerifyResult{OK: true}

	var started bool

	expectedPrev := map[int16][]byte{} // hash cuối đã kiểm của từng chuỗi; chuỗi chưa gặp bắt đầu từ nil

	fail := func(id int64, reason string) (AuditVerifyResult, error) {
		res.OK, res.BrokenID, res.Reason = false, id, reason
		return res, nil
	}

	for rows.Next() {
		var f auditFields

		var (
			prev, hash []byte
			shard      int16
		)

		if err := rows.Scan(&f.ID, &f.ActorID, &f.ActorEmail, &f.Action, &f.EntryID, &f.Detail, &f.IP, &f.CreatedAt,
			&prev, &hash, &shard); err != nil {
			return AuditVerifyResult{}, err
		}

		if hash == nil {
			if started {
				return fail(f.ID, "bản ghi thiếu hash giữa chuỗi")
			}

			res.Legacy++

			continue
		}

		started = true

		want, seen := expectedPrev[shard]
		if !seen {
			res.Chains++
		}

		if !bytes.Equal(prev, want) {
			return fail(f.ID, "chuỗi bị đứt: có bản ghi bị xóa, chèn hoặc chuyển chuỗi trước bản ghi này")
		}

		if !hmac.Equal(hash, auditHash(s.auditKey, want, f)) {
			return fail(f.ID, "nội dung bản ghi đã bị sửa")
		}

		expectedPrev[shard] = hash
		res.Checked++
	}

	return res, rows.Err()
}
