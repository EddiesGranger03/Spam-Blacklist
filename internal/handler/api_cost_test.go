package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vsf/internal/apikey"
	"vsf/internal/cache"
	"vsf/internal/checker"
	"vsf/internal/model"
)

func TestItemCost(t *testing.T) {
	deep := "https://a.example.test" + strings.Repeat("/seg", 16) + "?a=1"
	cases := []struct {
		typ, value string
		want       int
	}{
		{"phone", "+84912345678", 1},
		{"url", "https://example.com/", 1},
		{"url", "example.com", 1},
		{"url", "https://www.shop.example.com/a/b/c/d?x=1", 1}, // 4 tầng, 4 label: URL thường
		{"url", deep, 1 + (16-4)/2},
		{"url", "https://a.test" + strings.Repeat("/a", 990), 16},                                          // ~1.000 tầng: trần
		{"url", "https://a.test/p/q/r/s/t/u/v/w?token=" + strings.Repeat("x", 1750), 1 + 2 + 5},            // ~1,8 KB
		{"url", "https://a.test\\a\\b\\c\\d\\e\\f", 2},                                                     // gạch ngược tính như "/"
		{"url", "https://a.test/a%2Fb%2fc%2Fd%2Fe%2Ff", 2},                                                 // %2f tính như "/"
		{"url", "https://a.b.c.d.e.f.example.test/", 1 + (8-4)/2},
	}

	for _, c := range cases {
		if got := itemCost(c.typ, c.value); got != c.want {
			t.Errorf("itemCost(%s, %.60q) = %d, want %d", c.typ, c.value, got, c.want)
		}
	}
}

type constFilter bool

func (f constFilter) Test(uint64) bool { return bool(f) }

type constEpoch string

func (e constEpoch) Epoch() string { return string(e) }

// apiTestHandler dựng Handler tối thiểu (không DB, không Redis): checker với filter luôn âm, rate limit trong bộ nhớ.
func apiTestHandler() *Handler {
	chk := checker.New("VN", constFilter(false), cache.Noop{}, nil, constEpoch("e"))
	return &Handler{Deps: Deps{APIKeys: apikey.NewService(nil, nil, 1000), Checker: chk}}
}

func postBatch(h *Handler, k *model.APIKey, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v1/check/batch", strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), apiKeyKey, k))
	w := httptest.NewRecorder()
	h.apiCheckBatch(w, r)

	return w
}

// U7: body > 1 MiB phải là 413 (trước đây 400 "invalid JSON body"); JSON sai vẫn 400.
func TestCheckBatchBodyTooLarge(t *testing.T) {
	h := apiTestHandler()
	k := &model.APIKey{ID: 1, RPSLimit: 1000}

	big := `{"items":[{"type":"url","value":"https://a.test/x"}],"region":"` + strings.Repeat("z", 1<<20+10) + `"}`
	if w := postBatch(h, k, big); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body > 1 MiB: status %d (%s), want 413", w.Code, w.Body.String())
	}

	if w := postBatch(h, k, `{"items":[`); w.Code != http.StatusBadRequest {
		t.Fatalf("broken JSON: status %d, want 400", w.Code)
	}
}

// U5: lô URL sâu bị trừ theo chi phí. Key rps_limit=20: lô 2 URL 16-17 tầng (cost 7 + 7 = 14) qua; lô thứ hai cũng 14
// thì bị 429 vì xô chỉ còn ~6. Trước khi sửa mỗi lô chỉ tốn 2 đơn vị nên cả hai đều qua.
// Lô URL thường vẫn tốn đúng số mục: 20 mục qua ngay với xô 20.
func TestCheckBatchChargesDeepURLCost(t *testing.T) {
	deep := "https://a.example.test" + strings.Repeat("/seg", 16)
	body, _ := json.Marshal(map[string]any{"items": []checker.Item{{Type: "url", Value: deep}, {Type: "url", Value: deep + "/x"}}})

	h := apiTestHandler()
	k := &model.APIKey{ID: 7, RPSLimit: 20}

	if w := postBatch(h, k, string(body)); w.Code != http.StatusOK {
		t.Fatalf("first deep batch: %d %s", w.Code, w.Body.String())
	}

	if w := postBatch(h, k, string(body)); w.Code != http.StatusTooManyRequests {
		t.Fatalf("second deep batch: status %d, want 429 (cost-weighted)", w.Code)
	}

	short := make([]checker.Item, 20)
	for i := range short {
		short[i] = checker.Item{Type: "url", Value: "https://shop.example.com/a/b"}
	}

	body, _ = json.Marshal(map[string]any{"items": short})
	if w := postBatch(h, &model.APIKey{ID: 8, RPSLimit: 20}, string(body)); w.Code != http.StatusOK {
		t.Fatalf("20 short URLs with rps_limit=20: status %d, want 200 (cost 1 each)", w.Code)
	}
}

// Lô đắt hơn cỡ xô vẫn qua được một lần (kẹp ở cỡ xô) thay vì 429 mãi mãi.
func TestCheckBatchCostClampedToBurst(t *testing.T) {
	items := make([]checker.Item, 10)
	for i := range items {
		items[i] = checker.Item{Type: "url", Value: "https://a.test" + strings.Repeat("/a", 990)} // cost 16
	}

	body, _ := json.Marshal(map[string]any{"items": items})
	if w := postBatch(apiTestHandler(), &model.APIKey{ID: 9, RPSLimit: 100}, string(body)); w.Code != http.StatusOK {
		t.Fatalf("cost 160 > burst 100: status %d, want 200 (clamped)", w.Code)
	}
}
