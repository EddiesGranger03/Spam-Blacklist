package checker

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vsf/internal/model"
	"vsf/internal/normalize"
)

// blockingFinder đếm số lời gọi FindMatches đang chạy cùng lúc (mỗi lời gọi ngủ một chút để các goroutine chồng lên nhau).
type blockingFinder struct {
	cur, peak atomic.Int64
}

func (f *blockingFinder) FindMatches(context.Context, []normalize.Key) ([]model.Entry, error) {
	n := f.cur.Add(1)
	for {
		p := f.peak.Load()
		if n <= p || f.peak.CompareAndSwap(p, n) {
			break
		}
	}

	time.Sleep(5 * time.Millisecond)
	f.cur.Add(-1)

	return nil, nil
}

// U6: nhiều request batch đồng thời không được vượt trần toàn cục, và kết quả vẫn đúng thứ tự.
// Trước khi sửa (chỉ có trần 16 mỗi request), 4 request × 16 mục chạy tới ~64 mục cùng lúc.
func TestCheckBatchGlobalConcurrencyLimit(t *testing.T) {
	fd := &blockingFinder{}
	c := New("VN", fakeFilter{answer: true}, newMemCache(), fd, fakeEpoch{v: "e1"})
	c.SetBatchConcurrency(3)

	var wg sync.WaitGroup

	for r := 0; r < 4; r++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			items := make([]Item, 16)
			for i := range items {
				items[i] = Item{Type: "url", Value: fmt.Sprintf("https://r%d-i%d.example.test/", r, i)}
			}

			out := c.CheckBatch(context.Background(), items)
			for i, res := range out {
				if want := items[i].Value; res.Input != want || res.Error != "" {
					t.Errorf("request %d item %d: input %q err %q, want %q", r, i, res.Input, res.Error, want)
				}
			}
		}()
	}

	wg.Wait()

	if p := fd.peak.Load(); p > 3 {
		t.Fatalf("peak concurrent lookups = %d, want <= 3 (global CHECK_BATCH_WORKERS)", p)
	}
}

// Request bị hủy trong lúc chờ chỗ trống: các mục chưa chạy trả "request canceled", không treo.
func TestCheckBatchCanceledWhileQueued(t *testing.T) {
	c := New("VN", fakeFilter{answer: false}, newMemCache(), &blockingFinder{}, fakeEpoch{v: "e1"})
	c.SetBatchConcurrency(1)
	c.batchSlots <- struct{}{} // chiếm chỗ duy nhất

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	out := c.CheckBatch(ctx, []Item{{Type: "url", Value: "https://a.test/"}, {Type: "url", Value: "https://b.test/"}})
	for i, r := range out {
		if r.Error != "request canceled" {
			t.Fatalf("item %d: error %q, want request canceled", i, r.Error)
		}
	}
}
