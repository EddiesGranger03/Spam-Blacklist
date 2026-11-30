package filter

import (
	"bytes"
	"math/rand/v2"
	"sync"
	"testing"
)

func measuredFPR(test func(uint64) bool, probes int) float64 {
	rng := rand.New(rand.NewPCG(1234, 5678)) // random 64-bit probes are practically never members
	hits := 0

	for range probes {
		if test(rng.Uint64()) {
			hits++
		}
	}

	return float64(hits) / float64(probes)
}

func TestWide16BitFilter(t *testing.T) {
	k := randomKeys(500_000, 1)

	f, err := BuildBinaryFuse(k, Width16)
	if err != nil {
		t.Fatal(err)
	}

	for _, h := range k {
		if !f.Contains(h) {
			t.Fatalf("false negative %d", h)
		}
	}

	// About 18 bits per key, false positives about 1/65536 = 0.0015%.
	perKey := float64(f.SizeBytes()) * 8 / float64(len(k))
	rate := measuredFPR(f.Contains, 2_000_000)
	t.Logf("16 bit: %.1f bits/key, FPR %.4f%%", perKey, 100*rate)

	if f.Bits() != 16 || perKey > 20 || rate > 0.00008 {
		t.Fatalf("bits=%d perKey=%.1f fpr=%f", f.Bits(), perKey, rate)
	}

	var buf bytes.Buffer
	if _, err := f.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}

	raw := buf.Bytes()

	g, err := ReadBinaryFuse(bytes.NewReader(raw), 1<<30, Width16)
	if err != nil {
		t.Fatal(err)
	}

	for _, h := range k {
		if !g.Contains(h) {
			t.Fatalf("false negative after round trip %d", h)
		}
	}

	if _, err := ReadBinaryFuse(bytes.NewReader(raw), f.SizeBytes()-1, Width16); err == nil {
		t.Fatal("size limit must count 2 bytes per fingerprint")
	}

	if _, err := ReadBinaryFuse(bytes.NewReader(raw[:len(raw)-1]), 1<<30, Width16); err == nil {
		t.Fatal("truncated payload accepted")
	}

	if _, err := BuildBinaryFuse(k, 12); err == nil {
		t.Fatal("width 12 accepted")
	}
}

// The delta layer must stay far below the static layer's rate, otherwise 16-bit fingerprints buy little.
func TestDeltaRateAtRebuildThreshold(t *testing.T) {
	l := NewLayered(&BinaryFuse{}, MinDeltaCapacity)

	for _, h := range randomKeys(MinDeltaCapacity*7/10, 2) {
		l.Add(h)
	}

	rate := measuredFPR(l.Test, 2_000_000)
	t.Logf("delta at 70%%: FPR %.4f%%, %d bytes", 100*rate, l.Stats().Bytes)

	if rate > 0.0002 {
		t.Fatalf("delta FPR %f", rate)
	}
}

// Test reads the lock-free layers before the removed-set. While other hashes are removed and re-added concurrently, a
// hash that stays present is always reported, a removed one never is, and a finished Readd is visible.
func TestLayeredTestWithConcurrentRemoveAndReadd(t *testing.T) {
	k := randomKeys(10_000, 3)

	f, err := BuildBinaryFuse(k, Width16)
	if err != nil {
		t.Fatal(err)
	}

	l := NewLayered(f, 0)
	stays, gone, churn := k[0], k[1], k[2:200]
	l.Remove(gone)

	stop := make(chan struct{})

	var wg sync.WaitGroup

	wg.Add(1)

	go func() {
		defer wg.Done()

		for {
			for _, h := range churn {
				l.Remove(h)
				l.Readd(h)

				if !l.Test(h) {
					t.Errorf("hash not visible after Readd returned: %d", h)
					return
				}
			}

			select {
			case <-stop:
				return
			default:
			}
		}
	}()

	for range 200_000 {
		if !l.Test(stays) {
			t.Fatal("false negative on an untouched hash")
		}

		if l.Test(gone) {
			t.Fatal("removed hash reported")
		}

		_ = l.Test(churn[7])
	}

	close(stop)
	wg.Wait()
}
