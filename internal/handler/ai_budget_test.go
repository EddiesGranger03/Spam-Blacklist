package handler

import (
	"fmt"
	"testing"
	"time"
)

// Hết ngân sách thời gian của lô: mục chưa bắt đầu trả "retry" (không phải "error"), không ghi gì; gửi lại thì được tạo.
// Trước khi sửa, cả lô dùng chung một deadline 10 s: trên Postgres fsync=on lô 1000 mục có ~17% mục cuối thành
// "error"/internal_error.
func TestAIVerdictsBudgetExceededReturnsRetry(t *testing.T) {
	e := newAIE2E(t)

	old := aiBatchBudget
	aiBatchBudget = -time.Second // hết ngân sách ngay từ mục đầu
	t.Cleanup(func() { aiBatchBudget = old })

	batch := make([]map[string]any, 5)
	for i := range batch {
		batch[i] = map[string]any{"url": fmt.Sprintf("%s-%d.com", uniq("budget"), i), "verdict": "scam", "confidence": 0.8}
	}

	code, out, raw := e.post(t, e.aiKey, items(batch...))
	if code != 200 || out.Summary["retry"] != 5 || out.Summary["created"] != 0 || out.Summary["error"] != 0 {
		t.Fatalf("over budget: %d %v %.300s", code, out.Summary, raw)
	}

	for _, r := range out.Results {
		if r.Value == "" || r.MatchType == "" {
			t.Fatalf("retry result must still carry match_type/value: %+v", r)
		}
	}

	aiBatchBudget = old

	if code, out, raw := e.post(t, e.aiKey, items(batch...)); code != 200 || out.Summary["created"] != 5 {
		t.Fatalf("resend: %d %v %.300s", code, out.Summary, raw)
	}
}
