package store

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Nhật ký request (migration 012): ghi theo lô bằng COPY, chia bảng theo ngày (UTC).

// RequestRow là một lượt check đã được niêm phong (giá trị không bao giờ ở dạng rõ).
type RequestRow struct {
	TS         time.Time
	APIKeyID   int64
	Endpoint   string
	Type       string
	Result     string
	EntryID    int64 // 0 = không khớp entry nào
	RiskLevel  int16
	Lookalike  string
	Blind      []byte
	Enc        []byte
	KeyVersion int16
}

var requestCols = []string{"ts", "api_key_id", "endpoint", "type", "result", "entry_id", "risk_level", "lookalike",
	"value_blind", "value_enc", "key_version"}

// requestPartitions nhớ các ngày đã có partition, để COPY không phải hỏi lại DB mỗi lô.
var requestPartitions sync.Map // partKey -> struct{}

// partKey: tập partition đã biết gắn với từng pool (mỗi DB một tập; test dùng nhiều DB trong một tiến trình).
type partKey struct {
	pool any
	name string
}

func requestPartition(day time.Time) string { return "check_requests_" + day.UTC().Format("20060102") }

// EnsureRequestPartitions tạo partition cho mọi ngày (UTC) từ from tới to, nếu chưa có. Idempotent: nhiều pod gọi cùng
// lúc vẫn an toàn (IF NOT EXISTS; trùng tên do chạy đua thì bỏ qua).
func (s *Store) EnsureRequestPartitions(ctx context.Context, from, to time.Time) error {
	for d := from.UTC().Truncate(24 * time.Hour); !d.After(to.UTC()); d = d.Add(24 * time.Hour) {
		name := requestPartition(d)
		if _, ok := requestPartitions.Load(partKey{s.write, name}); ok {
			continue
		}

		// Tên bảng chỉ gồm chữ số do code sinh ra (không từ input), nên ghép chuỗi là an toàn.
		sql := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF check_requests FOR VALUES FROM ('%s') TO ('%s')`,
			name, d.Format(time.RFC3339), d.Add(24*time.Hour).Format(time.RFC3339))

		if _, err := s.write.Exec(ctx, sql); err != nil && !strings.Contains(err.Error(), "already exists") {
			return fmt.Errorf("create %s: %w", name, err)
		}

		requestPartitions.Store(partKey{s.write, name}, struct{}{})
	}

	return nil
}

// CopyRequests ghi một lô bằng COPY (một round-trip). Partition của các ngày trong lô được tạo trước nếu thiếu.
func (s *Store) CopyRequests(ctx context.Context, rows []RequestRow) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}

	lo, hi := rows[0].TS, rows[0].TS
	for _, r := range rows[1:] {
		lo, hi = minTime(lo, r.TS), maxTime(hi, r.TS)
	}

	if err := s.EnsureRequestPartitions(ctx, lo, hi); err != nil {
		return 0, err
	}

	return s.write.CopyFrom(ctx, pgx.Identifier{"check_requests"}, requestCols, pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) {
		r := rows[i]

		var entry any
		if r.EntryID > 0 {
			entry = r.EntryID
		}

		return []any{r.TS, r.APIKeyID, r.Endpoint, r.Type, r.Result, entry, r.RiskLevel, r.Lookalike, r.Blind, r.Enc,
			r.KeyVersion}, nil
	}))
}

// DropRequestPartitionsBefore xóa nguyên bảng của các ngày trước day (UTC). Trả số bảng đã xóa.
func (s *Store) DropRequestPartitionsBefore(ctx context.Context, day time.Time) (int, error) {
	rows, err := s.write.Query(ctx, `SELECT c.relname FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid JOIN pg_class p ON p.oid = i.inhparent
		WHERE p.relname = 'check_requests'`)
	if err != nil {
		return 0, err
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}

	cut := requestPartition(day)
	n := 0

	for _, name := range names {
		// Chỉ bảng đúng dạng check_requests_YYYYMMDD; so sánh chuỗi cùng độ dài = so sánh ngày.
		if len(name) != len(cut) || !strings.HasPrefix(name, "check_requests_") || name >= cut {
			continue
		}

		if _, err := s.write.Exec(ctx, "DROP TABLE IF EXISTS "+pgx.Identifier{name}.Sanitize()); err != nil {
			return n, err
		}

		requestPartitions.Delete(partKey{s.write, name})
		n++
	}

	return n, nil
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}

	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}

	return a
}
