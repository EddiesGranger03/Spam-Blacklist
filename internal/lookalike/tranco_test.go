package lookalike

import (
	"bufio"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

// TestTrancoFalsePositives đo tỉ lệ gắn cờ trên danh sách domain phổ biến Tranco (https://tranco-list.eu, file
// top-1m.csv dạng "rank,domain"). Chỉ chạy khi đặt LOOKALIKE_TRANCO_FILE:
//
//	LOOKALIKE_TRANCO_FILE=/path/top-1m.csv go test -run Tranco -v ./internal/lookalike
//
// Domain trong top list phần lớn là hợp lệ (dù có lẫn vài domain lừa đảo), nên số bị gắn cờ là CẬN TRÊN của báo nhầm.
// Đặt LOOKALIKE_TRANCO_MAX_RATE (vd "0.001") để test fail khi tỉ lệ gắn cờ vượt ngưỡng.
func TestTrancoFalsePositives(t *testing.T) {
	path := os.Getenv("LOOKALIKE_TRANCO_FILE")
	if path == "" {
		t.Skip("LOOKALIKE_TRANCO_FILE not set")
	}

	f, err := os.Open(path) // #nosec G304 -- file đo do người chạy test chỉ định
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	d := detector(t)

	type hit struct {
		rank   int
		domain string
		f      Finding
	}

	var (
		total, invalid int
		hits           []hit
		byReason       = map[Reason]int{}
	)

	// Đo thêm hai luật KHÔNG bật trong sản phẩm, để có số liệu khi cân nhắc bật: typo (Damerau-Levenshtein = 1
	// với label thương hiệu dài >= 6) và combo chữ thật (một phần tách "-" giống hệt thương hiệu dài >= 4).
	var typoHits, comboHits []string

	brands := map[string]string{}
	for _, p := range d.list {
		brands[p.brand] = p.domain
	}

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		rankS, dom, ok := strings.Cut(sc.Text(), ",")
		if !ok {
			continue
		}

		rank, _ := strconv.Atoi(rankS)
		total++

		h, err := idna.Lookup.ToASCII(strings.ToLower(strings.TrimSpace(dom)))
		if err != nil {
			invalid++
			continue
		}

		h = strings.TrimPrefix(h, "www.")

		if etld1, err := publicsuffix.EffectiveTLDPlusOne(h); err == nil && !d.Protected(h) {
			label, _, _ := strings.Cut(etld1, ".")
			for b, of := range brands {
				if len(b) >= 6 && label != b && damerau1(label, b) {
					typoHits = append(typoHits, dom+" -> "+of)
				}
			}

			if strings.Contains(label, "-") {
				for tok := range strings.SplitSeq(label, "-") {
					if of, ok := brands[tok]; ok && len(tok) >= 4 {
						comboHits = append(comboHits, dom+" -> "+of)
						break
					}
				}
			}
		}
		if fd := d.CheckHost(h); fd.Found() {
			byReason[fd.Reason]++
			hits = append(hits, hit{rank, dom, fd})
		}
	}

	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}

	rate := float64(len(hits)) / float64(total)
	t.Logf("domains=%d invalid=%d flagged=%d rate=%.5f%% by_reason=%v", total, invalid, len(hits), rate*100, byReason)

	sort.Slice(hits, func(i, j int) bool { return hits[i].rank < hits[j].rank })

	for _, h := range hits {
		t.Logf("rank=%d %s -> %s (%s)", h.rank, h.domain, h.f.Of, h.f.Reason)
	}

	t.Logf("[không bật] typo1: %d domain (%.4f%%); combo chữ thật: %d domain (%.4f%%)",
		len(typoHits), 100*float64(len(typoHits))/float64(total), len(comboHits), 100*float64(len(comboHits))/float64(total))

	for _, x := range typoHits {
		t.Logf("typo1 %s", x)
	}

	for _, x := range comboHits {
		t.Logf("combo %s", x)
	}

	if s := os.Getenv("LOOKALIKE_TRANCO_MAX_RATE"); s != "" {
		max, err := strconv.ParseFloat(s, 64)
		if err != nil {
			t.Fatal(err)
		}

		if rate > max {
			t.Fatalf("flag rate %.5f > %.5f", rate, max)
		}
	}
}

// damerau1: a và b cách nhau đúng một phép sửa (thêm, xóa, thay, hoặc đổi chỗ hai ký tự kề nhau). O(len).
func damerau1(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}

	if len(b)-len(a) > 1 {
		return false
	}

	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}

	if len(a) == len(b) {
		if i == len(a) {
			return false
		}

		if a[i+1:] == b[i+1:] {
			return true // thay
		}

		return i+1 < len(a) && a[i] == b[i+1] && a[i+1] == b[i] && a[i+2:] == b[i+2:] // đổi chỗ
	}

	return a[i:] == b[i+1:] // thêm/xóa
}
