package normalize_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"vsf/internal/cache"
	"vsf/internal/checker"
	"vsf/internal/filter"
	"vsf/internal/model"
	"vsf/internal/normalize"
	"vsf/internal/seal"
)

// Đầu vào benchmark: số điện thoại làm mốc, URL ngắn, URL đúng 16 tầng, URL 2048 ký tự (giới hạn đầu vào) gồm ~1000
// tầng path, và URL có port lạ + %2F (sinh thêm biến thể).
var benchInputs = []struct {
	name string
	typ  normalize.Type
	in   string
}{
	{"phone", normalize.TypePhone, "0901 234 567"},
	{"url_short", normalize.TypeURL, "https://www.luadao.com/login?utm_source=fb&id=5"},
	{"url_16_levels", normalize.TypeURL, "https://luadao.com/" + strings.TrimSuffix(strings.Repeat("seg/", 16), "/")},
	{"url_2048_chars", normalize.TypeURL, "luadao.com/" + strings.Repeat("a/", (normalize.MaxURLLength-len("luadao.com/"))/2)},
	{"url_port_encoded_slash", normalize.TypeURL, "http://luadao.com:8080/a%2Fb/c/d?x=1"},
}

// BenchmarkCandidates: chuẩn hóa + sinh khóa + xxhash (không có pepper).
func BenchmarkCandidates(b *testing.B) {
	for _, bi := range benchInputs {
		b.Run(bi.name, func(b *testing.B) {
			_, keys, err := normalize.Candidates(bi.typ, bi.in, "VN")
			if err != nil {
				b.Fatal(err)
			}

			b.ReportAllocs()
			b.ReportMetric(float64(len(keys)), "keys")

			for i := 0; i < b.N; i++ {
				if _, _, err := normalize.Candidates(bi.typ, bi.in, "VN"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkCandidatesHMAC: như production khi bật mã hóa lưu trữ — mỗi khóa thêm một HMAC-SHA256 (chỉ mục blind).
// Không gọi normalize.SetHasher (toàn cục, không gỡ được) mà băm lại từng khóa bằng đúng hàm Hasher của seal.
func BenchmarkCandidatesHMAC(b *testing.B) {
	sl, err := seal.New("0123456789abcdef0123456789abcdef-data", "fedcba9876543210fedcba9876543210-pepper", 1)
	if err != nil {
		b.Fatal(err)
	}

	h := sl.Hasher()

	for _, bi := range benchInputs {
		b.Run(bi.name, func(b *testing.B) {
			b.ReportAllocs()

			for i := 0; i < b.N; i++ {
				_, keys, err := normalize.Candidates(bi.typ, bi.in, "VN")
				if err != nil {
					b.Fatal(err)
				}

				for _, k := range keys {
					h(string(k.Type), string(k.MatchType), k.Value)
				}
			}
		})
	}
}

type nopFinder struct{}

func (nopFinder) FindMatches(context.Context, []normalize.Key) ([]model.Entry, error) {
	return nil, nil
}

type fixedEpoch struct{}

func (fixedEpoch) Epoch() string { return "1" }

// BenchmarkCheckSafe: đường check trong tiến trình cho giá trị sạch (trường hợp phổ biến): chuẩn hóa, sinh khóa, test
// filter thật (BinaryFuse8 1 triệu khóa) và trả về ngay khi filter âm. Không có DB/HTTP.
func BenchmarkCheckSafe(b *testing.B) {
	keys := make([]uint64, 1_000_000)
	for i := range keys {
		keys[i] = uint64(i)*0x9E3779B97F4A7C15 + 1
	}

	fuse, err := filter.BuildBinaryFuse8(filter.DedupeSorted(sortU64(keys)))
	if err != nil {
		b.Fatal(err)
	}

	m := filter.NewManager()
	m.Swap(filter.NewLayered(fuse, filter.DefaultDeltaCapacity(uint64(len(keys)))), filter.Source{})

	chk := checker.New("VN", m, cache.Noop{}, nopFinder{}, fixedEpoch{})

	for _, bi := range benchInputs {
		b.Run(bi.name, func(b *testing.B) {
			b.ReportAllocs()

			for i := 0; i < b.N; i++ {
				if _, err := chk.Check(context.Background(), bi.typ, bi.in); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func sortU64(a []uint64) []uint64 {
	out := append([]uint64(nil), a...)
	slices.Sort(out)

	return out
}
