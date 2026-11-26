package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"vsf/internal/model"
)

// #nosec G101 -- chỉ là danh sách tên cột SQL trong câu lệnh, không phải bí mật (false positive)
const apiKeyCols = `id, name, prefix, key_hash, status, rps_limit, max_batch, daily_quota, expires_at, rotated_from,
	created_by, created_at, last_used_at, revoked_at, scopes`

// scanAPIKey đọc một dòng API key từ kết quả truy vấn.
func scanAPIKey(row rowScanner) (model.APIKey, error) {
	var k model.APIKey
	err := row.Scan(&k.ID, &k.Name, &k.Prefix, &k.KeyHash, &k.Status, &k.RPSLimit, &k.MaxBatch, &k.DailyQuota,
		&k.ExpiresAt, &k.RotatedFrom, &k.CreatedBy, &k.CreatedAt, &k.LastUsedAt, &k.RevokedAt, &k.Scopes)
	return k, err
}

type NewAPIKey struct {
	Name        string
	Prefix      string
	KeyHash     []byte
	RPSLimit    int
	MaxBatch    int
	DailyQuota  int64
	ExpiresAt   *time.Time
	RotatedFrom *int64
	Scopes      []string // rỗng = mặc định {check} (như key cũ)
}

// ErrInvalidScope: scope không nằm trong model.Scopes.
var ErrInvalidScope = errors.New("invalid api key scope")

// cleanScopes kiểm tra và chuẩn hóa danh sách scope (bỏ trùng, theo thứ tự model.Scopes). Rỗng -> {check}.
func cleanScopes(in []string) ([]string, error) {
	if len(in) == 0 {
		return []string{model.ScopeCheck}, nil
	}

	out := make([]string, 0, len(model.Scopes))

	for _, s := range in {
		if !slices.Contains(model.Scopes, s) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidScope, s)
		}
	}

	for _, s := range model.Scopes {
		if slices.Contains(in, s) {
			out = append(out, s)
		}
	}

	return out, nil
}

// CreateAPIKey tạo API key mới (chỉ lưu hash), đồng thời ghi audit.
func (s *Store) CreateAPIKey(ctx context.Context, n NewAPIKey, actor model.Actor) (model.APIKey, error) {
	tx, err := s.write.Begin(ctx)
	if err != nil {
		return model.APIKey{}, err
	}

	defer tx.Rollback(ctx)

	scopes, err := cleanScopes(n.Scopes)
	if err != nil {
		return model.APIKey{}, err
	}

	k, err := scanAPIKey(tx.QueryRow(ctx, `INSERT INTO api_keys
		(name, prefix, key_hash, rps_limit, max_batch, daily_quota, expires_at, rotated_from, created_by, scopes)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING `+apiKeyCols,
		n.Name, n.Prefix, n.KeyHash, n.RPSLimit, n.MaxBatch, n.DailyQuota, n.ExpiresAt, n.RotatedFrom, actor.Email, scopes))
	if err != nil {
		if isUniqueViolation(err) {
			return model.APIKey{}, ErrDuplicate
		}

		return model.APIKey{}, err
	}

	if err := s.writeAudit(ctx, tx, actor, "apikey.create", 0, map[string]any{
		"id": k.ID, "name": k.Name, "prefix": k.Prefix, "rotated_from": k.RotatedFrom, "scopes": k.Scopes,
		"max_batch": k.MaxBatch}); err != nil {
		return model.APIKey{}, err
	}

	return k, tx.Commit(ctx)
}

// GetAPIKeyByPrefix tìm API key theo tiền tố hiển thị, dùng khi xác thực.
func (s *Store) GetAPIKeyByPrefix(ctx context.Context, prefix string) (model.APIKey, error) {
	k, err := scanAPIKey(s.write.QueryRow(ctx, `SELECT `+apiKeyCols+` FROM api_keys WHERE prefix=$1`, prefix))
	return k, mapNotFound(err)
}

// GetAPIKey lấy một API key theo ID.
func (s *Store) GetAPIKey(ctx context.Context, id int64) (model.APIKey, error) {
	k, err := scanAPIKey(s.write.QueryRow(ctx, `SELECT `+apiKeyCols+` FROM api_keys WHERE id=$1`, id))
	return k, mapNotFound(err)
}

// ListAPIKeys liệt kê các API key.
func (s *Store) ListAPIKeys(ctx context.Context) ([]model.APIKey, error) {
	rows, err := s.write.Query(ctx, `SELECT `+apiKeyCols+` FROM api_keys ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}

	defer rows.Close()
	var out []model.APIKey

	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, k)
	}

	return out, rows.Err()
}

// RevokeAPIKey thu hồi một API key (đánh dấu vô hiệu).
func (s *Store) RevokeAPIKey(ctx context.Context, id int64, actor model.Actor) error {
	tx, err := s.write.Begin(ctx)
	if err != nil {
		return err
	}

	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE api_keys SET status='revoked', revoked_at=now() WHERE id=$1 AND status='active'`, id)
	if err != nil {
		return err
	}

	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}

	if err := s.writeAudit(ctx, tx, actor, "apikey.revoke", 0, map[string]any{"id": id}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// SetAPIKeyScopes đổi scope (và cỡ batch tối đa) của một API key đang active, ghi audit before/after.
// Caller phải gọi apikey.Service.Invalidate(prefix) để instance hiện tại thấy ngay; instance khác thấy sau tối đa
// cacheTTL (30 s) như khi thu hồi key.
func (s *Store) SetAPIKeyScopes(ctx context.Context, id int64, scopes []string, maxBatch int, actor model.Actor) (model.APIKey, error) {
	clean, err := cleanScopes(scopes)
	if err != nil {
		return model.APIKey{}, err
	}

	if maxBatch < 0 {
		return model.APIKey{}, fmt.Errorf("max_batch must be >= 0")
	}

	tx, err := s.write.Begin(ctx)
	if err != nil {
		return model.APIKey{}, err
	}

	defer tx.Rollback(ctx)

	before, err := scanAPIKey(tx.QueryRow(ctx, `SELECT `+apiKeyCols+` FROM api_keys WHERE id=$1 AND status='active' FOR UPDATE`, id))
	if err != nil {
		return model.APIKey{}, mapNotFound(err)
	}

	k, err := scanAPIKey(tx.QueryRow(ctx, `UPDATE api_keys SET scopes=$2, max_batch=$3 WHERE id=$1 RETURNING `+apiKeyCols,
		id, clean, maxBatch))
	if err != nil {
		return model.APIKey{}, err
	}

	if err := s.writeAudit(ctx, tx, actor, "apikey.scopes", 0, map[string]any{"id": id, "name": k.Name,
		"before": map[string]any{"scopes": before.Scopes, "max_batch": before.MaxBatch},
		"after":  map[string]any{"scopes": k.Scopes, "max_batch": k.MaxBatch}}); err != nil {
		return model.APIKey{}, err
	}

	return k, tx.Commit(ctx)
}

// SetAPIKeyExpiry đặt ngày hết hạn cho một API key.
func (s *Store) SetAPIKeyExpiry(ctx context.Context, id int64, at time.Time) error {
	_, err := s.write.Exec(ctx, `UPDATE api_keys SET expires_at=$2 WHERE id=$1`, id, at)
	return err
}

// TouchAPIKeys cập nhật thời điểm dùng gần nhất cho các API key vừa được sử dụng.
func (s *Store) TouchAPIKeys(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}

	_, err := s.write.Exec(ctx, `UPDATE api_keys SET last_used_at=now() WHERE id = ANY($1)`, ids)
	return err
}
