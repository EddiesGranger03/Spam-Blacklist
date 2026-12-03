package store

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"vsf/internal/model"
	"vsf/internal/normalize"
)

// lastOps trả về các dòng change_log (hash, op) có seq > afterSeq, theo thứ tự seq.
func lastOps(t *testing.T, s *Store, afterSeq int64) []model.Change {
	t.Helper()

	rows, err := s.write.Query(context.Background(),
		`SELECT seq, value_hash, op FROM change_log WHERE seq > $1 ORDER BY seq`, afterSeq)
	if err != nil {
		t.Fatal(err)
	}

	defer rows.Close()

	var out []model.Change

	for rows.Next() {
		var c model.Change
		if err := rows.Scan(&c.Seq, &c.Hash, &c.Op); err != nil {
			t.Fatal(err)
		}

		out = append(out, c)
	}

	return out
}

func maxSeq(t *testing.T, s *Store) int64 {
	t.Helper()

	var n int64
	if err := s.write.QueryRow(context.Background(), `SELECT COALESCE(max(seq),0) FROM change_log`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	return n
}

// TestStatusTransitionsLogCorrectOps kiểm tra op ghi vào change_log cho create / đổi status / delete.
func TestStatusTransitionsLogCorrectOps(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	k := mustKey(t, normalize.TypePhone, "", "0905111001")
	in := model.EntryInput{Category: "spam", RiskScore: 10}

	step := func(name string, fn func(), want int16) {
		t.Helper()

		before := maxSeq(t, s)
		fn()

		ops := lastOps(t, s, before)
		if len(ops) != 1 || ops[0].Op != want || ops[0].Hash != k.Hash {
			t.Fatalf("%s: change_log = %+v, want one row hash=%d op=%d", name, ops, k.Hash, want)
		}
	}

	var e model.Entry

	step("create BLACKLIST", func() {
		var err error
		if e, err = s.CreateEntry(ctx, k, in, actor); err != nil || e.Status != model.StatusBlacklist {
			t.Fatalf("%+v %v", e, err)
		}
	}, model.OpAdd)

	toWL := in
	toWL.Status = model.StatusWhitelist

	step("BLACKLIST->WHITELIST", func() {
		got, err := s.UpdateEntry(ctx, e.ID, toWL, actor)
		if err != nil || got.Status != model.StatusWhitelist {
			t.Fatalf("%+v %v", got, err)
		}
	}, model.OpRemove)

	toBL := in
	toBL.Status = model.StatusBlacklist

	step("WHITELIST->BLACKLIST", func() {
		got, err := s.UpdateEntry(ctx, e.ID, toBL, actor)
		if err != nil || got.Status != model.StatusBlacklist {
			t.Fatalf("%+v %v", got, err)
		}
	}, model.OpAdd)

	step("update with empty status keeps status", func() {
		got, err := s.UpdateEntry(ctx, e.ID, in, actor)
		if err != nil || got.Status != model.StatusBlacklist {
			t.Fatalf("%+v %v", got, err)
		}
	}, model.OpAdd)

	step("delete", func() {
		if err := s.DeleteEntry(ctx, e.ID, actor); err != nil {
			t.Fatal(err)
		}
	}, model.OpRemove)

	// Create WHITELIST: không thêm vào filter (op remove) nhưng vẫn có dòng để epoch đổi.
	k2 := mustKey(t, normalize.TypePhone, "", "0905111002")
	before := maxSeq(t, s)

	if _, err := s.CreateEntry(ctx, k2, toWL, actor); err != nil {
		t.Fatal(err)
	}

	if ops := lastOps(t, s, before); len(ops) != 1 || ops[0].Op != model.OpRemove || ops[0].Hash != k2.Hash {
		t.Fatalf("create WHITELIST: %+v", ops)
	}

	n := 0
	if err := s.AllHashes(ctx, func(uint64) { n++ }); err != nil || n != 0 {
		t.Fatalf("AllHashes must skip WHITELIST rows: n=%d err=%v", n, err)
	}

	bad := in
	bad.Status = "MAYBE"

	if _, err := s.UpdateEntry(ctx, 1, bad, actor); !errors.Is(err, normalize.ErrInvalid) {
		t.Fatalf("invalid status: %v", err)
	}

	if _, err := s.CreateEntry(ctx, mustKey(t, normalize.TypePhone, "", "0905111003"), bad, actor); !errors.Is(err, normalize.ErrInvalid) {
		t.Fatalf("invalid status on create: %v", err)
	}

	// ListEntries lọc theo status.
	wl, _, err := s.ListEntries(ctx, ListFilter{Status: model.StatusWhitelist})
	if err != nil || len(wl) != 1 || wl[0].Status != model.StatusWhitelist {
		t.Fatalf("list WHITELIST = %+v %v", wl, err)
	}

	if bl, _, err := s.ListEntries(ctx, ListFilter{Status: model.StatusBlacklist}); err != nil || len(bl) != 0 {
		t.Fatalf("list BLACKLIST = %+v %v", bl, err)
	}
}

// TestUpdateEntryKeyMovesRow kiểm tra đổi giá trị: id giữ nguyên, dòng chuyển partition, change_log 2 dòng, trùng -> ErrDuplicate.
func TestUpdateEntryKeyMovesRow(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	in := model.EntryInput{Category: "scam", RiskScore: 60, Note: "keep me"}

	partOf := func(id int64) string {
		var p string
		if err := s.write.QueryRow(ctx, `SELECT tableoid::regclass::text FROM blacklist_entries WHERE id=$1`, id).Scan(&p); err != nil {
			t.Fatal(err)
		}

		return p
	}

	curK := mustKey(t, normalize.TypePhone, "", "0905222001")

	e, err := s.CreateEntry(ctx, curK, in, actor)
	if err != nil {
		t.Fatal(err)
	}

	// Đổi giá trị liên tục cho tới khi dòng thật sự nhảy sang partition khác (32 partition nên chỉ vài lần).
	var (
		moved bool
		ops   []model.Change
		oldK  normalize.Key
		newK  normalize.Key
	)

	for i := 0; i < 100 && !moved; i++ {
		oldK = curK
		newK = mustKey(t, normalize.TypePhone, "", fmt.Sprintf("09052230%02d", i))
		oldPart := partOf(e.ID)
		before := maxSeq(t, s)

		got, err := s.UpdateEntryKey(ctx, e.ID, in, &newK, actor)
		if err != nil {
			t.Fatal(err)
		}

		if got.ID != e.ID || got.Value != newK.Value || got.Note != "keep me" || got.CreatedBy != e.CreatedBy || !got.CreatedAt.Equal(e.CreatedAt) {
			t.Fatalf("moved entry = %+v (orig %+v)", got, e)
		}

		curK = newK
		ops = lastOps(t, s, before)
		moved = partOf(e.ID) != oldPart
	}

	if !moved {
		t.Fatal("row never changed partition after 100 value changes")
	}

	if len(ops) != 2 || ops[0].Hash != oldK.Hash || ops[0].Op != model.OpRemove || ops[1].Hash != newK.Hash || ops[1].Op != model.OpAdd {
		t.Fatalf("change_log = %+v, want remove(old hash)+add(new hash)", ops)
	}

	if m, err := s.FindMatches(ctx, []normalize.Key{oldK}); err != nil || len(m) != 0 {
		t.Fatalf("old value must be gone: %+v %v", m, err)
	}

	if m, err := s.FindMatches(ctx, []normalize.Key{newK}); err != nil || len(m) != 1 || m[0].ID != e.ID {
		t.Fatalf("new value must match with the same id: %+v %v", m, err)
	}

	// Đổi cả value và status sang WHITELIST: hash mới cũng op remove.
	third := mustKey(t, normalize.TypePhone, "", "0905225999")
	toWL := in
	toWL.Status = model.StatusWhitelist
	before := maxSeq(t, s)

	if _, err := s.UpdateEntryKey(ctx, e.ID, toWL, &third, actor); err != nil {
		t.Fatal(err)
	}

	ops = lastOps(t, s, before)
	if len(ops) != 2 || ops[0].Op != model.OpRemove || ops[1].Op != model.OpRemove || ops[1].Hash != third.Hash {
		t.Fatalf("change_log (value + WHITELIST) = %+v", ops)
	}

	// Trùng entry khác -> ErrDuplicate; dòng cũ và change_log không đổi.
	other := mustKey(t, normalize.TypePhone, "", "0905226001")
	if _, err := s.CreateEntry(ctx, other, in, actor); err != nil {
		t.Fatal(err)
	}

	before = maxSeq(t, s)

	if _, err := s.UpdateEntryKey(ctx, e.ID, in, &other, actor); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("want ErrDuplicate, got %v", err)
	}

	if cur, err := s.GetEntry(ctx, e.ID); err != nil || cur.Value != third.Value || cur.Status != model.StatusWhitelist {
		t.Fatalf("entry changed after a failed move: %+v %v", cur, err)
	}

	if ops := lastOps(t, s, before); len(ops) != 0 {
		t.Fatalf("failed move must not write change_log: %+v", ops)
	}

	// Không cho đổi type.
	urlKey := mustKey(t, normalize.TypeURL, normalize.MatchDomain, "evil.com")
	if _, err := s.UpdateEntryKey(ctx, e.ID, in, &urlKey, actor); !errors.Is(err, normalize.ErrInvalid) {
		t.Fatalf("type change must be rejected: %v", err)
	}
}

// TestWhitelistHasNoThreatCategory kiểm tra luật none/0 của WHITELIST trên mọi đường ghi: create, update, đổi giá trị, import.
func TestWhitelistHasNoThreatCategory(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	spam := model.EntryInput{Category: "spam", RiskScore: 50}
	with := func(status, category string) model.EntryInput {
		return model.EntryInput{Status: status, Category: category, RiskScore: 50}
	}

	check := func(name string, e model.Entry, err error, status, category string, risk int) {
		t.Helper()

		if err != nil || e.Status != status || e.Category != category || e.RiskScore != risk {
			t.Fatalf("%s: got %s/%s/%d err=%v, want %s/%s/%d", name, e.Status, e.Category, e.RiskScore, err, status, category, risk)
		}
	}

	k := mustKey(t, normalize.TypePhone, "", "0905333001")

	// BLACKLIST (kể cả status rỗng) không được mang none.
	for _, st := range []string{"", model.StatusBlacklist} {
		if _, err := s.CreateEntry(ctx, k, with(st, model.CategoryNone), actor); !errors.Is(err, normalize.ErrInvalid) {
			t.Fatalf("create status %q with none: %v", st, err)
		}
	}

	e, err := s.CreateEntry(ctx, k, with(model.StatusWhitelist, "spam"), actor)
	check("create WHITELIST", e, err, model.StatusWhitelist, model.CategoryNone, 0)

	got, err := s.UpdateEntry(ctx, e.ID, spam, actor)
	check("blank-status update", got, err, model.StatusWhitelist, model.CategoryNone, 0)

	got, err = s.UpdateEntryIfUnchanged(ctx, e.ID, spam, got.UpdatedAt, actor)
	check("if-unchanged update", got, err, model.StatusWhitelist, model.CategoryNone, 0)

	k2 := mustKey(t, normalize.TypePhone, "", "0905333002")
	got, err = s.UpdateEntryKey(ctx, e.ID, spam, &k2, actor)
	check("value change", got, err, model.StatusWhitelist, model.CategoryNone, 0)

	// Dòng WHITELIST cũ còn mang scam/80: import ghi đè phải đưa về none/0, các trường khác vẫn cập nhật.
	if _, err := s.write.Exec(ctx, `UPDATE blacklist_entries SET category='scam', risk_score=80 WHERE id=$1`, e.ID); err != nil {
		t.Fatal(err)
	}

	bl := mustKey(t, normalize.TypePhone, "", "0905333003")
	if _, err := s.CreateEntry(ctx, bl, spam, actor); err != nil {
		t.Fatal(err)
	}

	imp := model.EntryInput{Category: "phishing", RiskScore: 90, Source: "csv", Note: "imported"}

	res, err := s.Import(ctx, &sliceIter{rows: []ImportRow{{Key: k2, Input: imp}, {Key: bl, Input: imp}}}, actor)
	if err != nil || res.Updated != 2 {
		t.Fatalf("import: %+v %v", res, err)
	}

	got, err = s.GetEntry(ctx, e.ID)
	check("import over WHITELIST", got, err, model.StatusWhitelist, model.CategoryNone, 0)

	if got.Source != "csv" || got.Note != "imported" {
		t.Fatalf("other imported fields must still update: %+v", got)
	}

	m, err := s.FindMatches(ctx, []normalize.Key{bl})
	if err != nil || len(m) != 1 {
		t.Fatalf("find BLACKLIST: %+v %v", m, err)
	}

	check("import over BLACKLIST", m[0], nil, model.StatusBlacklist, "phishing", 90)

	// Import thẳng một dòng none (không qua iterator CSV) cũng bị từ chối.
	none := ImportRow{Key: k, Input: model.EntryInput{Category: model.CategoryNone}}
	if _, err := s.Import(ctx, &sliceIter{rows: []ImportRow{none}}, actor); !errors.Is(err, normalize.ErrInvalid) {
		t.Fatalf("import none: %v", err)
	}

	// WHITELIST -> BLACKLIST cần category thật, cả khi đổi giá trị cùng lúc; lần bị từ chối không đổi gì.
	for _, nk := range []*normalize.Key{nil, &k} {
		if _, err := s.UpdateEntryKey(ctx, e.ID, with(model.StatusBlacklist, model.CategoryNone), nk, actor); !errors.Is(err, normalize.ErrInvalid) {
			t.Fatalf("flip with none: %v", err)
		}
	}

	got, err = s.GetEntry(ctx, e.ID)
	check("after rejected flip", got, err, model.StatusWhitelist, model.CategoryNone, 0)

	got, err = s.UpdateEntry(ctx, e.ID, with(model.StatusBlacklist, "scam"), actor)
	check("flip with scam", got, err, model.StatusBlacklist, "scam", 50)

	if _, err := s.UpdateEntry(ctx, e.ID, with("", model.CategoryNone), actor); !errors.Is(err, normalize.ErrInvalid) {
		t.Fatalf("blank-status update of a BLACKLIST row with none: %v", err)
	}
}

// TestImportAsWhitelist kiểm tra nạp WHITELIST: dòng mới là none/0, dòng BLACKLIST giữ nguyên và không bị gỡ khỏi filter.
func TestImportAsWhitelist(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	good := mustKey(t, normalize.TypeURL, normalize.MatchDomain, "good.vn")
	bad := mustKey(t, normalize.TypeURL, normalize.MatchDomain, "bad.vn")

	if _, err := s.CreateEntry(ctx, bad, model.EntryInput{Category: "scam", RiskScore: 80}, actor); err != nil {
		t.Fatal(err)
	}

	for i, want := range []ImportResult{{Inserted: 1, Skipped: 1, Rows: 2, Batches: 1}, {Updated: 1, Skipped: 1, Rows: 2, Batches: 1}} {
		it := &sliceIter{rows: []ImportRow{{Key: good}, {Key: bad}}}
		if res, err := s.ImportWith(ctx, it, actor, ImportOptions{Status: model.StatusWhitelist}); err != nil || res != want {
			t.Fatalf("import %d: %+v %v, want %+v", i, res, err, want)
		}
	}

	g, err := s.FindMatches(ctx, []normalize.Key{good})
	if err != nil || len(g) != 1 || g[0].Status != model.StatusWhitelist || g[0].Category != model.CategoryNone || g[0].RiskScore != 0 {
		t.Fatalf("good: %+v %v", g, err)
	}

	b, err := s.FindMatches(ctx, []normalize.Key{bad})
	if err != nil || len(b) != 1 || b[0].Status != model.StatusBlacklist || b[0].Category != "scam" || b[0].RiskScore != 80 {
		t.Fatalf("bad: %+v %v", b, err)
	}

	var goodAdd, badRemove int

	err = s.write.QueryRow(ctx, `SELECT count(*) FILTER (WHERE value_hash=$1 AND op IS DISTINCT FROM 2),
		count(*) FILTER (WHERE value_hash=$2 AND op=2) FROM change_log`, good.Hash, bad.Hash).Scan(&goodAdd, &badRemove)
	if err != nil || goodAdd != 0 || badRemove != 0 {
		t.Fatalf("change_log: whitelist add=%d, blacklist remove=%d, %v", goodAdd, badRemove, err)
	}

	if _, err := s.ImportWith(ctx, &sliceIter{}, actor, ImportOptions{Status: "x"}); !errors.Is(err, normalize.ErrInvalid) {
		t.Fatalf("unknown status: %v", err)
	}
}
