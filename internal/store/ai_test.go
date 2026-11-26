package store

import (
	"context"
	"errors"
	"testing"

	"vsf/internal/model"
	"vsf/internal/normalize"
)

// UpdateEntryIfUnchanged: admin sửa entry giữa lúc AI đọc và AI ghi -> ErrConflict, bản của admin còn nguyên.
// AIKeyStates: entry AI ghi là AIOwned cho tới khi có ai sửa; entry AI ghi rồi bị xóa là Removed.
func TestAIOwnershipAndConditionalUpdate(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	ai := model.Actor{Email: "ai:test"}

	k := mustKey(t, "url", "domain", "ai-owned-example.com")

	e, err := s.CreateEntry(ctx, k, model.EntryInput{Category: "scam", RiskScore: 90, Source: "ai:test"}, ai)
	if err != nil {
		t.Fatal(err)
	}

	if err := s.RecordAIEntry(ctx, k, e, 1, "test"); err != nil {
		t.Fatal(err)
	}

	st, err := s.AIKeyStates(ctx, []normalize.Key{k})
	if err != nil || st[0].Entry == nil || !st[0].AIOwned || st[0].Removed {
		t.Fatalf("AI vừa ghi phải là AIOwned: %+v %v", st, err)
	}

	// Admin sửa -> updated_at đổi.
	if _, err := s.UpdateEntry(ctx, e.ID, model.EntryInput{Category: "other", RiskScore: 5}, actor); err != nil {
		t.Fatal(err)
	}

	if _, err := s.UpdateEntryIfUnchanged(ctx, e.ID, model.EntryInput{Category: "malware", RiskScore: 99}, e.UpdatedAt, ai); !errors.Is(err, ErrConflict) {
		t.Fatalf("ghi dựa trên bản cũ phải ErrConflict, got %v", err)
	}

	got, _ := s.GetEntry(ctx, e.ID)
	if got.Category != "other" || got.RiskScore != 5 {
		t.Fatalf("bản của admin bị ghi đè: %+v", got)
	}

	st, _ = s.AIKeyStates(ctx, []normalize.Key{k})
	if st[0].AIOwned {
		t.Fatal("entry admin đã sửa không còn là của AI")
	}

	// Đúng updated_at hiện tại -> ghi được (hàm không chặn oan).
	if _, err := s.UpdateEntryIfUnchanged(ctx, e.ID, model.EntryInput{Category: "spam", RiskScore: 1}, got.UpdatedAt, actor); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteEntry(ctx, e.ID, actor); err != nil {
		t.Fatal(err)
	}

	st, _ = s.AIKeyStates(ctx, []normalize.Key{k})
	if st[0].Entry != nil || !st[0].Removed {
		t.Fatalf("entry AI đã bị gỡ phải là Removed: %+v", st[0])
	}
}
