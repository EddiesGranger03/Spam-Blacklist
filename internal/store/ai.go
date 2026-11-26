package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"vsf/internal/model"
	"vsf/internal/normalize"
)

// AAD của các cột mã hóa trong ai_notifications: gắn bản mã với đúng cột, không tráo được sang cột của entry.
const (
	aadAIValue  = "ai_notification.value"
	aadAIReason = "ai_notification.reason"
)

// Action của một AI notification (cột ai_notifications.action).
const (
	AIActionCreated           = "created"            // AI đã thêm entry BLACKLIST
	AIActionUpdated           = "updated"            // AI đã cập nhật entry do chính AI tạo (category/risk)
	AIActionConflictAdmin     = "conflict_admin"     // entry do admin tạo/sửa, AI đề xuất khác: không ghi
	AIActionConflictWhitelist = "conflict_whitelist" // entry là WHITELIST, AI bảo độc hại: không ghi
	AIActionSafeListed        = "safe_listed"        // AI bảo safe nhưng URL đang bị chặn: không xóa gì
	AIActionSuspicious        = "suspicious"         // AI nghi ngờ (chưa đủ để chặn): chờ admin xem
)

// Resolution khi admin xử lý một notification (cột ai_notifications.resolution).
const (
	AIResolutionAck       = "ack"
	AIResolutionRemoved   = "removed"
	AIResolutionWhitelist = "whitelisted"
)

// AIKeyState là trạng thái hiện tại của một khóa (type, match_type, value) đối với AI.
type AIKeyState struct {
	Entry *model.Entry // entry hiện có (kể cả đã hết hạn); nil = chưa có
	// AIOwned: entry do AI ghi và từ đó không ai sửa (updated_at vẫn bằng giá trị ngay sau lần AI ghi). Chỉ khi đó AI
	// mới được cập nhật entry; mọi thay đổi khác (admin sửa, import, đổi status) làm mất quyền này.
	AIOwned bool
	// Removed: AI đã từng ghi entry cho khóa này và entry đó không còn (ai đó đã gỡ): AI không được thêm lại.
	Removed bool
}

type keyIdent struct {
	hash    int64
	typ, mt string
	blind   string
}

func identOf(k normalize.Key) keyIdent {
	return keyIdent{k.Hash, string(k.Type), string(k.MatchType), string(k.Blind)}
}

func blindOrEmpty(b []byte) []byte {
	if b == nil {
		return []byte{}
	}

	return b
}

// AIKeyStates tra trạng thái của nhiều khóa trong 2 truy vấn (primary, đọc cả entry đã hết hạn vì ràng buộc unique vẫn
// tính chúng). Kết quả cùng thứ tự với keys.
func (s *Store) AIKeyStates(ctx context.Context, keys []normalize.Key) ([]AIKeyState, error) {
	out := make([]AIKeyState, len(keys))
	if len(keys) == 0 {
		return out, nil
	}

	hashes := make([]int64, len(keys))
	types := make([]string, len(keys))
	mts := make([]string, len(keys))
	blinds := make([][]byte, len(keys))
	index := make(map[keyIdent][]int, len(keys))

	for i, k := range keys {
		hashes[i], types[i], mts[i], blinds[i] = k.Hash, string(k.Type), string(k.MatchType), blindOrEmpty(k.Blind)
		id := identOf(k)
		index[id] = append(index[id], i)
	}

	rows, err := s.write.Query(ctx, `SELECT `+entryCols+`, value_hash, value_blind
		FROM blacklist_entries
		WHERE value_hash = ANY($1::bigint[]) AND value_blind = ANY($4::bytea[])
		  AND type = ANY($2::text[]) AND match_type = ANY($3::text[])`, hashes, types, mts, blinds)
	if err != nil {
		return nil, err
	}

	for rows.Next() {
		var (
			hash  int64
			blind []byte
		)

		e, err := s.scanEntry(rows, &hash, &blind)
		if err != nil {
			rows.Close()
			return nil, err
		}

		for _, i := range index[keyIdent{hash, e.Type, e.MatchType, string(blind)}] {
			ec := e
			out[i].Entry = &ec
		}
	}

	rows.Close()

	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = s.write.Query(ctx, `SELECT entry_id, entry_updated_at, value_hash, type, match_type, value_blind
		FROM ai_entries
		WHERE value_hash = ANY($1::bigint[]) AND value_blind = ANY($4::bytea[])
		  AND type = ANY($2::text[]) AND match_type = ANY($3::text[])`, hashes, types, mts, blinds)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	for rows.Next() {
		var (
			entryID   int64
			updatedAt time.Time
			id        keyIdent
			blind     []byte
		)

		if err := rows.Scan(&entryID, &updatedAt, &id.hash, &id.typ, &id.mt, &blind); err != nil {
			return nil, err
		}

		id.blind = string(blind)

		for _, i := range index[id] {
			switch e := out[i].Entry; {
			case e == nil:
				out[i].Removed = true
			case e.ID == entryID && e.UpdatedAt.Equal(updatedAt):
				out[i].AIOwned = true
			}
		}
	}

	return out, rows.Err()
}

// AIPrior là kết quả trước đó của một external_id (để trả lời lần gửi lại mà không làm gì).
type AIPrior struct {
	EntryID *int64
	Action  string
}

// AIExternalIDs tìm các external_id mà key apiKeyID đã gửi và đã được ghi nhận (một truy vấn).
func (s *Store) AIExternalIDs(ctx context.Context, apiKeyID int64, ids []string) (map[string]AIPrior, error) {
	out := map[string]AIPrior{}
	if len(ids) == 0 {
		return out, nil
	}

	rows, err := s.write.Query(ctx, `SELECT external_id, entry_id, action FROM ai_notifications
		WHERE api_key_id = $1 AND external_id = ANY($2::text[]) AND external_id <> ''`, apiKeyID, ids)
	if err != nil {
		return nil, err
	}

	defer rows.Close()

	for rows.Next() {
		var (
			ext string
			p   AIPrior
		)

		if err := rows.Scan(&ext, &p.EntryID, &p.Action); err != nil {
			return nil, err
		}

		out[ext] = p
	}

	return out, rows.Err()
}

// RecordAIEntry ghi nhận entry e (vừa được AI tạo/cập nhật qua CreateEntry/UpdateEntryIfUnchanged) là của AI, kèm
// updated_at ngay sau lần ghi đó. Lỗi ở đây không làm hỏng dữ liệu: entry chỉ bị coi là của admin (AI không sửa được nữa).
func (s *Store) RecordAIEntry(ctx context.Context, key normalize.Key, e model.Entry, apiKeyID int64, keyName string) error {
	_, err := s.write.Exec(ctx, `INSERT INTO ai_entries
		(entry_id, type, match_type, value_hash, value_blind, api_key_id, key_name, entry_updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (value_hash, type, match_type, value_blind) DO UPDATE SET
			entry_id = EXCLUDED.entry_id, api_key_id = EXCLUDED.api_key_id, key_name = EXCLUDED.key_name,
			entry_updated_at = EXCLUDED.entry_updated_at, updated_at = now()`,
		e.ID, string(key.Type), string(key.MatchType), key.Hash, blindOrEmpty(key.Blind), apiKeyID, keyName, e.UpdatedAt)

	return err
}

// NewAINotification là một thông báo cần ghi cho admin.
type NewAINotification struct {
	APIKeyID   int64
	KeyName    string
	EntryID    *int64
	Key        normalize.Key
	Verdict    string
	Confidence float64
	Reason     string
	Model      string
	ExternalID string
	Action     string
}

// AddAINotifications ghi các thông báo trong một lượt gửi (pgx batch). Mỗi (khóa, action) chỉ có MỘT dòng chưa xử lý:
// gửi lại cùng đề xuất thì tăng hits/last_seen_at thay vì thêm dòng. Đề xuất có cùng (khóa, action, verdict) mà admin đã
// xử lý thì không tạo lại (admin đã xem đúng đề xuất đó).
func (s *Store) AddAINotifications(ctx context.Context, ns []NewAINotification) error {
	if len(ns) == 0 {
		return nil
	}

	if s.sealer == nil {
		return errNoSealer
	}

	var b pgx.Batch

	for _, n := range ns {
		valueEnc, err := s.sealer.Seal(n.Key.Value, aadAIValue)
		if err != nil {
			return err
		}

		reasonEnc, err := s.sealer.Seal(n.Reason, aadAIReason)
		if err != nil {
			return err
		}

		b.Queue(`INSERT INTO ai_notifications
			(api_key_id, key_name, entry_id, type, match_type, value_hash, value_blind, value_enc, reason_enc, key_version,
			 verdict, confidence, model, external_id, action)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15
			WHERE NOT EXISTS (SELECT 1 FROM ai_notifications d
				WHERE d.value_hash=$6 AND d.type=$4 AND d.match_type=$5 AND d.value_blind=$7 AND d.action=$15
				  AND d.verdict=$11 AND d.acknowledged_at IS NOT NULL)
			ON CONFLICT (value_hash, type, match_type, value_blind, action) WHERE acknowledged_at IS NULL DO UPDATE SET
				hits = ai_notifications.hits + 1, last_seen_at = now(),
				api_key_id = EXCLUDED.api_key_id, key_name = EXCLUDED.key_name,
				entry_id = COALESCE(EXCLUDED.entry_id, ai_notifications.entry_id),
				value_enc = EXCLUDED.value_enc, reason_enc = EXCLUDED.reason_enc, key_version = EXCLUDED.key_version,
				verdict = EXCLUDED.verdict, confidence = EXCLUDED.confidence, model = EXCLUDED.model,
				external_id = CASE WHEN EXCLUDED.external_id <> '' THEN EXCLUDED.external_id ELSE ai_notifications.external_id END`,
			n.APIKeyID, n.KeyName, n.EntryID, string(n.Key.Type), string(n.Key.MatchType), n.Key.Hash, blindOrEmpty(n.Key.Blind),
			valueEnc, reasonEnc, s.sealer.Version(), n.Verdict, float32(n.Confidence), n.Model, n.ExternalID, n.Action)
	}

	return s.write.SendBatch(ctx, &b).Close()
}

// #nosec G101 -- danh sách tên cột SQL, không phải bí mật
const aiNotifCols = `id, api_key_id, key_name, entry_id, type, match_type, value_enc, reason_enc, key_version, verdict,
	confidence, model, external_id, action, hits, created_at, last_seen_at, acknowledged_by, acknowledged_at, resolution`

func (s *Store) scanAINotification(row rowScanner) (model.AINotification, error) {
	var (
		n                   model.AINotification
		valueEnc, reasonEnc []byte
		version             int16
	)

	if err := row.Scan(&n.ID, &n.APIKeyID, &n.KeyName, &n.EntryID, &n.Type, &n.MatchType, &valueEnc, &reasonEnc, &version,
		&n.Verdict, &n.Confidence, &n.Model, &n.ExternalID, &n.Action, &n.Hits, &n.CreatedAt, &n.LastSeenAt,
		&n.AcknowledgedBy, &n.AcknowledgedAt, &n.Resolution); err != nil {
		return n, err
	}

	// Bảng này không được rekey/xoay khóa viết lại: khóa cũ đã gỡ thì chỉ hiện dấu thay vì làm hỏng cả trang.
	if s.sealer == nil {
		return n, errNoSealer
	}

	var err error
	if n.Value, err = s.sealer.OpenVersion(version, valueEnc, aadAIValue); err != nil {
		n.Value = "[không giải mã được]"
	}

	if n.Reason, err = s.sealer.OpenVersion(version, reasonEnc, aadAIReason); err != nil {
		n.Reason = "[không giải mã được]"
	}

	return n, nil
}

// AINotificationFilter lọc trang /admin/ai.
type AINotificationFilter struct {
	OpenOnly bool
	Cursor   int64 // id < Cursor
	Limit    int
}

// ListAINotifications liệt kê thông báo mới nhất trước (keyset theo id), kèm status hiện tại của entry liên quan.
func (s *Store) ListAINotifications(ctx context.Context, f AINotificationFilter) ([]model.AINotification, int64, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}

	q := `SELECT ` + aiNotifCols + ` FROM ai_notifications WHERE ($1 = 0 OR id < $1)`
	if f.OpenOnly {
		q += ` AND acknowledged_at IS NULL`
	}

	q += ` ORDER BY id DESC LIMIT $2`

	rows, err := s.write.Query(ctx, q, f.Cursor, f.Limit+1)
	if err != nil {
		return nil, 0, err
	}

	var out []model.AINotification

	for rows.Next() {
		n, err := s.scanAINotification(rows)
		if err != nil {
			rows.Close()
			return nil, 0, err
		}

		out = append(out, n)
	}

	rows.Close()

	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	var next int64
	if len(out) > f.Limit {
		out = out[:f.Limit]
		next = out[len(out)-1].ID
	}

	if err := s.fillEntryStatus(ctx, out); err != nil {
		return nil, 0, err
	}

	return out, next, nil
}

// fillEntryStatus đọc status hiện tại của các entry liên quan trong một truy vấn.
func (s *Store) fillEntryStatus(ctx context.Context, ns []model.AINotification) error {
	var ids []int64

	for _, n := range ns {
		if n.EntryID != nil {
			ids = append(ids, *n.EntryID)
		}
	}

	if len(ids) == 0 {
		return nil
	}

	rows, err := s.write.Query(ctx, `SELECT id, status FROM blacklist_entries WHERE id = ANY($1::bigint[])`, ids)
	if err != nil {
		return err
	}

	defer rows.Close()

	status := map[int64]string{}

	for rows.Next() {
		var (
			id int64
			st string
		)

		if err := rows.Scan(&id, &st); err != nil {
			return err
		}

		status[id] = st
	}

	for i := range ns {
		if ns[i].EntryID != nil {
			ns[i].EntryStatus = status[*ns[i].EntryID]
		}
	}

	return rows.Err()
}

// GetAINotification lấy một thông báo theo id.
func (s *Store) GetAINotification(ctx context.Context, id int64) (model.AINotification, error) {
	n, err := s.scanAINotification(s.write.QueryRow(ctx, `SELECT `+aiNotifCols+` FROM ai_notifications WHERE id=$1`, id))
	if err != nil {
		return n, mapNotFound(err)
	}

	ns := []model.AINotification{n}
	if err := s.fillEntryStatus(ctx, ns); err != nil {
		return n, err
	}

	return ns[0], nil
}

// CountOpenAINotifications đếm thông báo chưa xử lý, dừng ở limit (menu hiện "limit+" khi chạm trần) để trang admin
// không phải đếm hết khi AI gửi dồn.
func (s *Store) CountOpenAINotifications(ctx context.Context, limit int) (int, error) {
	var n int
	err := s.write.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM ai_notifications WHERE acknowledged_at IS NULL LIMIT $1) t`,
		limit).Scan(&n)

	return n, err
}

// ErrAlreadyHandled: thông báo đã được admin khác xử lý.
var ErrAlreadyHandled = errors.New("notification already handled")

// AckAINotification đánh dấu thông báo id đã xử lý với resolution, cùng mọi thông báo CHƯA xử lý khác của cùng entry
// (gỡ/chuyển whitelist một entry thì các đề xuất về nó cũng xong), và ghi audit "ai.<resolution>" trong cùng transaction.
func (s *Store) AckAINotification(ctx context.Context, id int64, resolution string, actor model.Actor) error {
	switch resolution {
	case AIResolutionAck, AIResolutionRemoved, AIResolutionWhitelist:
	default:
		return fmt.Errorf("%w: unknown resolution %q", normalize.ErrInvalid, resolution)
	}

	tx, err := s.write.Begin(ctx)
	if err != nil {
		return err
	}

	defer tx.Rollback(ctx)

	var (
		entryID *int64
		action  string
	)

	err = tx.QueryRow(ctx, `UPDATE ai_notifications SET acknowledged_by=$2, acknowledged_at=now(), resolution=$3
		WHERE id=$1 AND acknowledged_at IS NULL RETURNING entry_id, action`, id, actor.Email, resolution).Scan(&entryID, &action)
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ai_notifications WHERE id=$1)`, id).Scan(&exists); err != nil {
			return err
		}

		if exists {
			return ErrAlreadyHandled
		}

		return ErrNotFound
	} else if err != nil {
		return err
	}

	var also []int64

	if entryID != nil && resolution != AIResolutionAck {
		rows, err := tx.Query(ctx, `UPDATE ai_notifications SET acknowledged_by=$2, acknowledged_at=now(), resolution=$3
			WHERE entry_id=$1 AND acknowledged_at IS NULL RETURNING id`, *entryID, actor.Email, resolution)
		if err != nil {
			return err
		}

		for rows.Next() {
			var x int64
			if err := rows.Scan(&x); err != nil {
				rows.Close()
				return err
			}

			also = append(also, x)
		}

		rows.Close()

		if err := rows.Err(); err != nil {
			return err
		}
	}

	var eid int64
	if entryID != nil {
		eid = *entryID
	}

	if err := s.writeAudit(ctx, tx, actor, "ai."+resolution, eid, map[string]any{
		"notification_id": id, "action": action, "also_closed": also}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}
