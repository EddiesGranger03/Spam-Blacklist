package search

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/idna"

	"vsf/internal/model"
)

// fakeSource giữ các dòng và change_log trong RAM.
type fakeSource struct {
	rows    map[int64]model.SearchRow // theo id
	changes []model.Change
	onScan  func() // chạy một lần, ngay sau lô đọc đầu tiên
}

func (f *fakeSource) Head(context.Context) (string, int64, error) {
	if n := len(f.changes); n > 0 {
		return "1", f.changes[n-1].Seq, nil
	}

	return "0", 0, nil
}

func (f *fakeSource) ChangesSince(_ context.Context, _ string, seq int64, limit int) ([]model.Change, error) {
	out := f.changes[min(seq, int64(len(f.changes))):]
	return out[:min(len(out), limit)], nil
}

func (f *fakeSource) pick(keep func(model.SearchRow) bool) (out []model.SearchRow) {
	for _, r := range f.rows {
		if keep(r) {
			out = append(out, r)
		}
	}

	slices.SortFunc(out, func(a, b model.SearchRow) int { return int(a.ID - b.ID) })

	return out
}

func (f *fakeSource) SearchRowsAfter(_ context.Context, after int64, limit int) ([]model.SearchRow, error) {
	out := f.pick(func(r model.SearchRow) bool { return r.ID > after })

	if f.onScan != nil {
		fn := f.onScan
		f.onScan = nil
		fn()
	}

	return out[:min(len(out), limit)], nil
}

func (f *fakeSource) SearchRowsByHash(_ context.Context, hs []int64) ([]model.SearchRow, error) {
	return f.pick(func(r model.SearchRow) bool { return slices.Contains(hs, r.Hash) }), nil
}

func (f *fakeSource) put(r model.SearchRow) {
	f.rows[r.ID] = r
	f.log(r.Hash)
}

func (f *fakeSource) del(id int64) {
	h := f.rows[id].Hash
	delete(f.rows, id)
	f.log(h)
}

func (f *fakeSource) log(h int64) {
	f.changes = append(f.changes, model.Change{Seq: int64(len(f.changes) + 1), XID: "1", Hash: h})
}

func row(id int64, typ, status, cat, v string) model.SearchRow {
	return model.SearchRow{ID: id, Hash: id * 7, Type: typ, Status: status, Category: cat, Value: v}
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func find(t testing.TB, x *Index, q Query) []int64 {
	t.Helper()

	ids, _ := find2(t, x, q)

	return ids
}

func find2(t testing.TB, x *Index, q Query) (exact, similar []int64) {
	t.Helper()

	exact, similar, err := x.Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}

	return exact, similar
}

// TestSimilar kiểm tra nhóm "nhìn giống": đổi font, thay số, bộ lọc, và dòng thay đổi sau khi dựng.
func TestSimilar(t *testing.T) {
	ctx := context.Background()
	puny := func(s string) string {
		a, err := idna.Punycode.ToASCII(s)
		if err != nil {
			t.Fatal(err)
		}

		return a
	}

	f := &fakeSource{rows: map[int64]model.SearchRow{}}
	f.put(row(1, "url", "WHITELIST", "none", "facebook.com"))
	f.put(row(2, "url", "BLACKLIST", "phishing", puny("fаcebооk.com"))) // а, о Cyrillic
	f.put(row(3, "url", "BLACKLIST", "malware", "faceb00k.com/login"))
	f.put(row(4, "url", "BLACKLIST", "phishing", "v1etcombank.com"))
	f.put(row(5, "url", "BLACKLIST", "scam", "facebook1.com"))           // chứa đúng chữ: không phải similar
	f.put(row(6, "url", "BLACKLIST", "scam", puny("facebookа.com")))     // bản punycode chứa "facebook"
	f.put(row(7, "url", "BLACKLIST", "scam", "example.com/"+"faceb00k")) // chỉ xét host
	f.put(row(8, "phone", "BLACKLIST", "scam", "+84901000000"))

	x := New(f, quiet(), 100)
	if err := x.step(ctx); err != nil {
		t.Fatal(err)
	}

	check := func(name string, q Query, exact, similar []int64) {
		t.Helper()

		if e, s := find2(t, x, q); !slices.Equal(e, exact) || !slices.Equal(s, similar) {
			t.Errorf("%s: got %v %v, want %v %v", name, e, s, exact, similar)
		}
	}

	check("latin", Query{URL: "facebook"}, []int64{5, 1}, []int64{6, 3, 2})
	check("asc", Query{URL: "facebook", Asc: true}, []int64{1, 5}, []int64{2, 3, 6})
	check("pasted fake", Query{URL: "fаcebook"}, nil, []int64{6, 5, 3, 2})
	check("pasted punycode", Query{URL: puny("facebookа.com")}, []int64{6}, nil)
	check("1 for i", Query{URL: "vietcombank"}, nil, []int64{4})
	for _, g := range []struct{ fake, want string }{{"ь", "b"}, {"к", "k"}, {"κ", "k"}, {"м", "m"}, {"т", "t"}, {"в", "b"}, {"н", "h"}} {
		if lookFold(g.fake) != lookFold(g.want) {
			t.Errorf("%s should look like %s: %q", g.fake, g.want, lookFold(g.fake))
		}
	}

	check("category", Query{URL: "facebook", Category: "malware"}, nil, []int64{3})
	check("status", Query{URL: "facebook", Status: "WHITELIST"}, []int64{1}, nil)
	check("type phone", Query{URL: "facebook", Type: "phone"}, nil, nil)
	check("digits only", Query{URL: "00"}, []int64{7, 3}, nil)

	f.del(2)
	f.put(row(9, "url", "BLACKLIST", "phishing", puny("facebооk.net")))

	if err := x.step(ctx); err != nil {
		t.Fatal(err)
	}

	check("after changes", Query{URL: "facebook"}, []int64{5, 1}, []int64{9, 6, 3})
}

func TestSearchAndSync(t *testing.T) {
	ctx := context.Background()
	f := &fakeSource{rows: map[int64]model.SearchRow{}}
	f.put(row(1, "url", "BLACKLIST", "scam", "vinfast-sale.com/VinFast"))
	f.put(row(2, "phone", "BLACKLIST", "spam", "+84901234567"))
	f.put(row(3, "url", "WHITELIST", "none", "vinfast.vn"))
	f.put(row(4, "url", "BLACKLIST", "phishing", "0901.example"))
	f.put(row(5, "phone", "WHITELIST", "none", "+84384901000"))
	// Thay đổi trong lúc đang dựng không được mất.
	f.onScan = func() { f.del(4); f.put(row(6, "url", "BLACKLIST", "scam", "late-vinfast.com")) }

	x := New(f, quiet(), 100)
	if x.Ready() || (*Index)(nil).Ready() {
		t.Fatal("ready before build")
	}

	if err := x.step(ctx); err != nil || !x.Ready() {
		t.Fatal(err)
	}

	check := func(name string, q Query, want ...int64) {
		t.Helper()

		if got := find(t, x, q); !slices.Equal(got, want) {
			t.Errorf("%s: got %v want %v", name, got, want)
		}
	}

	check("contains, desc, one hit per row", Query{URL: "VINFAST"}, 6, 3, 1)
	check("asc", Query{URL: "vinfast", Asc: true}, 1, 3, 6)
	check("status", Query{URL: "vinfast", Status: "WHITELIST"}, 3)
	check("category", Query{URL: "vinfast", Category: "scam"}, 6, 1)
	check("blacklist + category", Query{URL: "vinfast", Status: "BLACKLIST", Category: "phishing"})
	check("phone prefix", Query{URL: "0901", Phone: "+84901"}, 2)
	check("phone digits", Query{Phone: "84901"}, 5, 2)
	check("type url", Query{URL: "vinfast", Phone: "+84", Type: "url"}, 6, 3, 1)
	check("type phone", Query{URL: "vinfast", Phone: "+84", Type: "phone"}, 5, 2)
	check("newline cannot span rows", Query{URL: "a\nb"})
	check("empty", Query{})

	// Sửa giá trị (hash đổi), đổi status, xóa, thêm.
	f.del(1)
	f.put(model.SearchRow{ID: 1, Hash: 999, Type: "url", Status: "BLACKLIST", Category: "scam", Value: "other.com"})
	f.put(row(3, "url", "BLACKLIST", "scam", "vinfast.vn"))
	f.put(row(9, "url", "BLACKLIST", "scam", "new-vinfast.com"))
	f.del(6)

	if err := x.step(ctx); err != nil {
		t.Fatal(err)
	}

	check("after changes", Query{URL: "vinfast"}, 9, 3)
	check("status changed", Query{URL: "vinfast", Status: "WHITELIST"})
	check("value changed", Query{URL: "other"}, 1)

	// Quá nhiều thay đổi: dựng lại khi change_log đứng yên.
	x.maxDel = 3
	f.put(row(10, "url", "BLACKLIST", "scam", "ten-vinfast.com"))

	for range 3 {
		if err := x.step(ctx); err != nil {
			t.Fatal(err)
		}
	}

	if len(x.dirty) != 0 {
		t.Errorf("not rebuilt: %d dirty", len(x.dirty))
	}

	check("after rebuild", Query{URL: "vinfast"}, 10, 9, 3)
}

func TestTooLarge(t *testing.T) {
	f := &fakeSource{rows: map[int64]model.SearchRow{}}
	f.put(row(1, "url", "BLACKLIST", "scam", "a.com"))
	f.put(row(2, "url", "BLACKLIST", "scam", "b.com"))

	x := New(f, quiet(), 1)
	x.Run(context.Background()) // tự dừng

	if x.Ready() {
		t.Fatal("must stay off")
	}
}

// TestSearchMatchesNaive so với cách quét từng dòng, trên nhiều chunk.
func TestSearchMatchesNaive(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	x := New(nil, quiet(), 0)
	var rows []model.SearchRow

	for c := range 3 {
		ch := &chunk{}

		for i := range 2000 {
			r := row(int64(c*2000+i+1), "url", "BLACKLIST", "scam", fmt.Sprintf("%x.com", rng.Intn(1<<20)))
			if rng.Intn(2) == 0 {
				r.Type, r.Value = "phone", fmt.Sprintf("+849%08d", rng.Intn(1e8))
			}

			ch.add(r)
			rows = append(rows, r)
		}

		x.base = append(x.base, ch)
	}

	for _, n := range []string{"1", "12", "ab", "0", ".com", "123", "m"} {
		var want []int64

		for _, r := range rows {
			if strings.Contains(r.Value, n) {
				want = append(want, r.ID)
			}
		}

		if got := find(t, x, Query{URL: n, Phone: n, Asc: true}); !slices.Equal(got, want) {
			t.Errorf("%q: got %d rows, want %d", n, len(got), len(want))
		}
	}
}

func BenchmarkSearch4M(b *testing.B) {
	x := New(nil, quiet(), 0)
	for c := range 4_000_000 / chunkRows {
		ch := &chunk{}
		for i := range chunkRows {
			ch.add(row(int64(c*chunkRows+i), "url", "BLACKLIST", "scam", fmt.Sprintf("some-host-%d.example.com", i*31+c)))
		}

		x.base = append(x.base, ch)
	}

	for _, n := range []string{"vinfast", "host-12345", "e"} {
		b.Run(n, func(b *testing.B) {
			for b.Loop() {
				find(b, x, Query{URL: n})
			}
		})
	}
}
