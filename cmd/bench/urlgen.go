package main

import (
	"bufio"
	"fmt"
	"io"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// urlEntry là một dòng type=url trong CSV đã import: match là domain|prefix|exact, value là khóa đã lưu.
type urlEntry struct{ match, value string }

// loadURLEntries đọc các dòng "url,<value>,<match_type>,..." của CSV (cùng file với -file của SĐT).
func loadURLEntries(path string) ([]urlEntry, error) {
	f, err := os.Open(path) // #nosec G304 -- đường dẫn CSV do người vận hành truyền qua flag của công cụ đo nội bộ
	if err != nil {
		return nil, err
	}

	defer f.Close()

	var out []urlEntry

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		p := strings.Split(sc.Text(), ",")
		if len(p) > 2 && p[0] == "url" {
			out = append(out, urlEntry{match: p[2], value: p[1]})
		}
	}

	return out, sc.Err()
}

// shapes là tỉ trọng các dạng URL KHÔNG trúng blacklist. Tên khóa dùng cho cờ -shapes.
var defaultShapes = "short=50,sub=15,deep=15,long=5,homoglyph=10,query=5"

type shapeWeights struct {
	names []string
	cum   []int
	total int
}

func parseShapes(s string) (shapeWeights, error) {
	var w shapeWeights

	valid := map[string]bool{"short": true, "sub": true, "deep": true, "long": true, "homoglyph": true, "query": true, "ultra": true}

	for _, part := range strings.Split(s, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 || !valid[kv[0]] {
			return w, fmt.Errorf("-shapes: %q không hợp lệ (dạng: short|sub|deep|long|homoglyph|query = trọng số)", part)
		}

		n, err := strconv.Atoi(kv[1])
		if err != nil || n < 0 {
			return w, fmt.Errorf("-shapes: trọng số %q không hợp lệ", kv[1])
		}

		w.total += n
		w.names = append(w.names, kv[0])
		w.cum = append(w.cum, w.total)
	}

	if w.total == 0 {
		return w, fmt.Errorf("-shapes: tổng trọng số phải > 0")
	}

	return w, nil
}

func (w shapeWeights) pick(rng *rand.Rand) string {
	r := rng.Intn(w.total)
	for i, c := range w.cum {
		if r < c {
			return w.names[i]
		}
	}

	return w.names[0]
}

var (
	segWords = []string{"login", "account", "verify", "secure", "update", "wallet", "pay", "bank", "support", "help", "id", "otp"}
	tlds     = []string{"com", "net", "vn", "xyz", "info", "top", "online"}
	// homoglyphs: host nhìn giống domain được bảo vệ (internal/lookalike/data/protected.txt). "а" và "о" là chữ Cyrillic.
	homoglyphs = []string{"gmаil.com", "g00gle.com", "login-gmаil.com", "gmail.com.evil-host.net", "faceb00k.com",
		"paypa1.com", "vietcombаnk.com.vn", "faceboоk.com", "rnomo.vn"}
)

func seg(rng *rand.Rand) string {
	return segWords[rng.Intn(len(segWords))] + strconv.Itoa(rng.Intn(1000))
}

func randHost(rng *rand.Rand) string {
	return "site" + strconv.Itoa(rng.Intn(1_000_000_000)) + "." + tlds[rng.Intn(len(tlds))]
}

func randPath(rng *rand.Rand, levels int) string {
	var b strings.Builder

	for i := 0; i < levels; i++ {
		b.WriteByte('/')
		b.WriteString(seg(rng))
	}

	return b.String()
}

// missURL sinh một URL không nằm trong blacklist theo dạng shape: short (host trần), sub (có subdomain),
// deep (12–20 tầng path), long (~1,8 KB), homoglyph (host giả domain được bảo vệ), query (có query dài vừa).
func missURL(rng *rand.Rand, shape string) string {
	switch shape {
	case "sub":
		return "https://" + seg(rng) + "." + randHost(rng) + randPath(rng, 1+rng.Intn(3))
	case "deep":
		return "https://" + randHost(rng) + randPath(rng, 12+rng.Intn(9)) + "?a=" + strconv.Itoa(rng.Intn(1000))
	case "ultra": // ~2 KB gồm ~1.000 tầng "/a": dạng rẻ nhất để kẻ tấn công nhồi nhiều tầng vào giới hạn 2048 B
		return "https://" + randHost(rng) + strings.Repeat("/a", 990)
	case "long":
		return "https://" + randHost(rng) + randPath(rng, 8) + "?token=" + strings.Repeat("x", 1700+rng.Intn(100))
	case "homoglyph":
		return "https://" + homoglyphs[rng.Intn(len(homoglyphs))] + randPath(rng, rng.Intn(3))
	case "query":
		return "https://" + randHost(rng) + randPath(rng, 2) + "?id=" + strconv.Itoa(rng.Intn(1e9)) + "&ref=" + seg(rng) + "&utm=" + seg(rng)
	default:
		return "https://" + randHost(rng) + "/"
	}
}

// hitURL sinh một URL phải trúng entry e: domain -> thêm subdomain/path bất kỳ, prefix -> kéo dài path, exact -> đúng nguyên giá trị.
func hitURL(rng *rand.Rand, e urlEntry) string {
	switch e.match {
	case "domain":
		pre := [...]string{"", "www.", "m.", "a.b."}[rng.Intn(4)]
		return "https://" + pre + e.value + randPath(rng, rng.Intn(6))
	case "prefix":
		return "https://" + e.value + randPath(rng, rng.Intn(4))
	default:
		return "https://" + e.value
	}
}

// itemGen sinh (type, value) cho mỗi request, theo -kind và -hit.
type itemGen struct {
	kind     string // phone | url | mixed
	urlRatio float64
	hit      float64
	phones   []string
	pickP    func() int
	urls     []urlEntry
	pickU    func() int
	shapes   shapeWeights
	rng      *rand.Rand
}

func (g *itemGen) next() (typ, val string) {
	isURL := g.kind == "url" || (g.kind == "mixed" && g.rng.Float64() < g.urlRatio)
	if !isURL {
		if g.pickP != nil && g.rng.Float64() < g.hit {
			return "phone", g.phones[g.pickP()]
		}

		return "phone", fmt.Sprintf("09%08d", g.rng.Intn(100000000))
	}

	if g.pickU != nil && g.rng.Float64() < g.hit {
		return "url", hitURL(g.rng, g.urls[g.pickU()])
	}

	return "url", missURL(g.rng, g.shapes.pick(g.rng))
}

// sample là một request đã đo: thời điểm gửi (tính từ lúc bắt đầu), độ trễ và mã trạng thái (0 = lỗi kết nối).
type sample struct {
	at   time.Duration
	d    time.Duration
	code int
}

// printWindows in p50/p99/max và số lỗi theo từng cửa sổ thời gian w (không in gì khi w <= 0).
func printWindows(out io.Writer, ss []sample, w time.Duration) {
	if w <= 0 || len(ss) == 0 {
		return
	}

	buckets := map[int][]sample{}
	maxB := 0

	for _, s := range ss {
		b := int(s.at / w)
		buckets[b] = append(buckets[b], s)
		maxB = max(maxB, b)
	}

	for b := 0; b <= maxB; b++ {
		bs := buckets[b]
		if len(bs) == 0 {
			continue
		}

		ds := make([]time.Duration, len(bs))
		bad := 0

		for i, s := range bs {
			ds[i] = s.d
			if s.code != 200 {
				bad++
			}
		}

		sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
		fmt.Fprintf(out, "window %s-%s n=%d rps=%.0f p50=%s p99=%s max=%s non200=%d\n",
			(time.Duration(b) * w).Round(time.Second), (time.Duration(b+1) * w).Round(time.Second), len(bs),
			float64(len(bs))/w.Seconds(), ds[len(ds)/2], ds[int(float64(len(ds)-1)*.99)], ds[len(ds)-1], bad)
	}
}

// pickKey trả key gửi đi: key cố định, hoặc (rand=true) một key giả đúng định dạng vsf_<8>_<32> mỗi lần.
func pickKey(rng *rand.Rand, key string, randomize bool) string {
	if !randomize {
		return key
	}

	const al = "abcdefghijklmnopqrstuvwxyz0123456789"

	b := make([]byte, 0, 45)
	b = append(b, "vsf_"...)

	for i := 0; i < 8; i++ {
		b = append(b, al[rng.Intn(len(al))])
	}

	b = append(b, '_')

	for i := 0; i < 32; i++ {
		b = append(b, al[rng.Intn(len(al))])
	}

	return string(b)
}
