package store

import (
	"context"
	"sort"
	"strings"
	"time"
)

// Hàng đợi URL chờ bộ phận AI đánh giá (migration 011). Ghi do package urlreview thực hiện ở nền; đọc/đánh dấu do API
// /v1/ai/queue và /v1/ai/verdicts. URL lưu ở đây ĐÃ được che giá trị tham số.

// AAD của các cột mã hóa trong url_review_queue.
const (
	aadReviewURL     = "url_review.url"
	aadReviewTarget  = "url_review.target"
	aadReviewReasons = "url_review.reasons"
)

// reviewMaxAttempts: một dòng được phát cho AI tối đa chừng này lần mà không có kết quả thì thôi phát lại.
const reviewMaxAttempts = 5

// Dọn hàng đợi theo đợt: mỗi lần gọi PurgeReviews xóa tối đa reviewPurgeChunk*reviewPurgeMaxChunks dòng mỗi loại.
const (
	reviewPurgeChunk     = 5000
	reviewPurgeMaxChunks = 200
)

// ReviewItem là một URL cần đánh giá.
type ReviewItem struct {
	ID        int64
	URL       string // đã che giá trị tham số
	Target    string // "host/path" (không tham số): thứ sẽ bị chặn nếu AI kết luận độc hại
	MatchType string // match_type dùng khi chặn Target
	Level     int    // 0 mẫu kiểm tra, 1 nghi ngờ, 2 nguy hiểm
	Score     float64
	Reasons   []string
	Hits      int64
	FirstSeen time.Time
	LastSeen  time.Time
}

// EnqueueReviews ghi một lô URL bằng MỘT câu lệnh: URL mới thêm dòng, URL đã có chỉ cộng hits (dòng đã hết hạn được mở
// lại như mới). Các URL trong lô phải khác nhau.
func (s *Store) EnqueueReviews(ctx context.Context, items []ReviewItem, ttl time.Duration) error {
	if len(items) == 0 {
		return nil
	}

	if s.sealer == nil {
		return errNoSealer
	}

	n := len(items)
	blinds, urls, targets, reasons := make([][]byte, n), make([][]byte, n), make([][]byte, n), make([][]byte, n)
	versions, levels := make([]int16, n), make([]int16, n)
	mts := make([]string, n)
	scores := make([]float32, n)
	hits := make([]int64, n)

	for i, it := range items {
		var err error

		blinds[i] = s.sealer.Blind("url_review", "masked", it.URL)

		if urls[i], err = s.sealer.Seal(it.URL, aadReviewURL); err != nil {
			return err
		}

		if targets[i], err = s.sealer.Seal(it.Target, aadReviewTarget); err != nil {
			return err
		}

		if reasons[i], err = s.sealer.Seal(strings.Join(it.Reasons, "\n"), aadReviewReasons); err != nil {
			return err
		}

		versions[i], mts[i], scores[i], hits[i] = s.sealer.Version(), it.MatchType, float32(it.Score), it.Hits
		levels[i] = int16(min(max(it.Level, 0), 2)) // #nosec G115 -- bounded to 0..2
	}

	_, err := s.write.Exec(ctx, `INSERT INTO url_review_queue AS q
		(url_blind, url_enc, target_enc, reasons_enc, key_version, match_type, level, score, hits, expires_at)
		SELECT *, now() + make_interval(secs => $10) FROM unnest($1::bytea[], $2::bytea[], $3::bytea[], $4::bytea[],
			$5::smallint[], $6::text[], $7::smallint[], $8::real[], $9::bigint[])
		ON CONFLICT (url_blind) DO UPDATE SET
			hits          = CASE WHEN q.expires_at <= now() THEN EXCLUDED.hits ELSE q.hits + EXCLUDED.hits END,
			last_seen_at  = now(),
			first_seen_at = CASE WHEN q.expires_at <= now() THEN now() ELSE q.first_seen_at END,
			done_at       = CASE WHEN q.expires_at <= now() THEN NULL ELSE q.done_at END,
			verdict       = CASE WHEN q.expires_at <= now() THEN NULL ELSE q.verdict END,
			attempts      = CASE WHEN q.expires_at <= now() THEN 0 ELSE q.attempts END,
			leased_until  = CASE WHEN q.expires_at <= now() THEN NULL ELSE q.leased_until END,
			expires_at    = CASE WHEN q.expires_at <= now() THEN EXCLUDED.expires_at ELSE q.expires_at END`,
		blinds, urls, targets, reasons, versions, mts, levels, scores, hits, ttl.Seconds())

	return err
}

const reviewCols = `id, url_enc, target_enc, reasons_enc, key_version, match_type, level, score, hits, first_seen_at,
	last_seen_at`

// scanReview giải mã một dòng; ok=false khi khóa dữ liệu của dòng không còn (dòng tạm thời, sẽ tự hết hạn).
func (s *Store) scanReview(row rowScanner) (it ReviewItem, ok bool, err error) {
	var (
		urlEnc, targetEnc, reasonsEnc []byte
		version                       int16
		score                         float32
	)

	if err := row.Scan(&it.ID, &urlEnc, &targetEnc, &reasonsEnc, &version, &it.MatchType, &it.Level, &score, &it.Hits,
		&it.FirstSeen, &it.LastSeen); err != nil {
		return it, false, err
	}

	it.Score = float64(int(score*100+0.5)) / 100

	var reasons string

	if it.URL, err = s.sealer.OpenVersion(version, urlEnc, aadReviewURL); err != nil {
		return it, false, nil
	}

	if it.Target, err = s.sealer.OpenVersion(version, targetEnc, aadReviewTarget); err != nil {
		return it, false, nil
	}

	if reasons, err = s.sealer.OpenVersion(version, reasonsEnc, aadReviewReasons); err != nil {
		return it, false, nil
	}

	if reasons != "" {
		it.Reasons = strings.Split(reasons, "\n")
	}

	return it, true, nil
}

func (s *Store) queryReviews(ctx context.Context, sql string, args ...any) ([]ReviewItem, error) {
	if s.sealer == nil {
		return nil, errNoSealer
	}

	rows, err := s.write.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ReviewItem

	for rows.Next() {
		it, ok, err := s.scanReview(rows)
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, it)
		}
	}

	return out, rows.Err()
}

// ClaimReviews giao tối đa limit URL chưa xử lý cho một AI worker, đáng ngại nhất trước, và khóa chúng trong lease:
// worker khác (FOR UPDATE SKIP LOCKED) không nhận trùng. Hết lease mà chưa có kết quả thì được giao lại, tối đa
// reviewMaxAttempts lần.
func (s *Store) ClaimReviews(ctx context.Context, limit int, lease time.Duration, apiKeyID int64) ([]ReviewItem, error) {
	out, err := s.queryReviews(ctx, `UPDATE url_review_queue SET
			leased_until = now() + make_interval(secs => $2), leased_by = $3, attempts = attempts + 1
		WHERE id IN (SELECT id FROM url_review_queue
			WHERE done_at IS NULL AND (leased_until IS NULL OR leased_until <= now()) AND expires_at > now()
				AND attempts < $4
			ORDER BY level DESC, score DESC, id LIMIT $1 FOR UPDATE SKIP LOCKED)
		RETURNING `+reviewCols, limit, lease.Seconds(), apiKeyID, reviewMaxAttempts)
	if err != nil {
		return nil, err
	}

	sort.Slice(out, func(i, j int) bool { // RETURNING không giữ thứ tự
		a, b := out[i], out[j]
		if a.Level != b.Level {
			return a.Level > b.Level
		}

		if a.Score != b.Score {
			return a.Score > b.Score
		}

		return a.ID < b.ID
	})

	return out, nil
}

// ReviewsByID trả các dòng còn hạn theo id (kể cả đã xử lý, để gửi lại kết quả vẫn idempotent).
func (s *Store) ReviewsByID(ctx context.Context, ids []int64) (map[int64]ReviewItem, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	items, err := s.queryReviews(ctx,
		`SELECT `+reviewCols+` FROM url_review_queue WHERE id = ANY($1::bigint[]) AND expires_at > now()`, ids)
	if err != nil {
		return nil, err
	}

	out := make(map[int64]ReviewItem, len(items))
	for _, it := range items {
		out[it.ID] = it
	}

	return out, nil
}

// CompleteReviews đánh dấu các dòng đã có kết quả (id -> verdict).
func (s *Store) CompleteReviews(ctx context.Context, verdicts map[int64]string) error {
	if len(verdicts) == 0 {
		return nil
	}

	ids := make([]int64, 0, len(verdicts))
	vs := make([]string, 0, len(verdicts))

	for id, v := range verdicts {
		ids, vs = append(ids, id), append(vs, v)
	}

	_, err := s.write.Exec(ctx, `UPDATE url_review_queue q SET done_at = now(), verdict = u.v, leased_until = NULL
		FROM unnest($1::bigint[], $2::text[]) AS u(id, v) WHERE q.id = u.id`, ids, vs)

	return err
}

// PurgeReviews xóa dòng hết hạn và, nếu số dòng chưa xử lý vượt maxPending, bỏ các dòng ít đáng ngại nhất. Xóa theo
// từng đợt reviewPurgeChunk dòng (khóa ngắn) cho tới khi hết phần thừa, nên trần được giữ cả khi nhiều pod cùng ghi.
func (s *Store) PurgeReviews(ctx context.Context, maxPending int) (int64, error) {
	var total int64

	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM url_review_queue WHERE id IN (SELECT id FROM url_review_queue WHERE expires_at <= now() LIMIT $1)`,
			[]any{reviewPurgeChunk}},
		{`DELETE FROM url_review_queue WHERE id IN (SELECT id FROM url_review_queue
			WHERE done_at IS NULL ORDER BY level DESC, score DESC, id OFFSET $2 LIMIT $1)`,
			[]any{reviewPurgeChunk, maxPending}},
	} {
		for range reviewPurgeMaxChunks {
			tag, err := s.write.Exec(ctx, q.sql, q.args...)
			if err != nil {
				return total, err
			}

			total += tag.RowsAffected()

			if tag.RowsAffected() < reviewPurgeChunk {
				break
			}
		}
	}

	return total, nil
}
