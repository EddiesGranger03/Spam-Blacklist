package normalize

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"testing"
)

// testdata/entry_keys_golden.tsv được sinh bằng luật chuẩn hóa TRƯỚC đợt gia cố path (commit 38ac9bd): mỗi dòng là
// match_type, đầu vào admin, giá trị đã lưu (đều ở dạng %q của Go). Corpus ~2100 dòng ngẫu nhiên có seed cố định
// trộn host (www, IDN, punycode, IP kiểu cũ, IPv6, port, userinfo), path (hoa/thường, ".", "..", %2e, %2F, %7e, ";param",
// Unicode) và query (tracking, thứ tự, giá trị lặp).
//
// Hai bất biến được kiểm chứng: (1) cùng đầu vào cho đúng giá trị (nên đúng hash và chỉ mục blind) như trước, tức là
// entry tạo mới không bị lệch với entry cũ; (2) CanonicalURLValue giữ nguyên mọi giá trị cũ, tức là migration
// chạy lại sẽ không đổi khóa (hay gộp nhầm) dòng nào của dữ liệu đang lưu.
func TestEntryKeysUnchangedForStoredData(t *testing.T) {
	f, err := os.Open("testdata/entry_keys_golden.tsv")
	if err != nil {
		t.Fatal(err)
	}

	defer f.Close()

	sc := bufio.NewScanner(f)
	n := 0

	for sc.Scan() {
		parts := strings.Split(sc.Text(), "\t")
		if len(parts) != 3 {
			t.Fatalf("dòng golden hỏng: %q", sc.Text())
		}

		m := MatchType(parts[0])

		in, err1 := strconv.Unquote(parts[1])
		want, err2 := strconv.Unquote(parts[2])

		if err1 != nil || err2 != nil {
			t.Fatalf("dòng golden hỏng: %q", sc.Text())
		}

		n++

		k, err := NormalizeEntry(TypeURL, m, in, "VN")
		if err != nil {
			t.Errorf("%s %q: trước đây hợp lệ (%q), giờ lỗi %v", m, in, want, err)
			continue
		}

		if k.Value != want {
			t.Errorf("%s %q: giá trị lưu đổi từ %q thành %q", m, in, want, k.Value)
		}

		if got, err := CanonicalURLValue(m, want); err != nil || got != want {
			t.Errorf("%s: migration sẽ đổi giá trị đã lưu %q thành %q (%v)", m, want, got, err)
		}

		// Giá trị đã lưu vẫn phải khớp chính nó qua Candidates (đường check).
		_, cands, err := Candidates(TypeURL, checkURLFor(m, want), "VN")
		if err != nil {
			t.Errorf("Candidates(%q): %v", want, err)
			continue
		}

		if !containsKey(cands, MakeKey(TypeURL, m, want)) {
			t.Errorf("%s %q: entry đã lưu không còn khớp URL của chính nó", m, want)
		}
	}

	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}

	if n < 2000 {
		t.Fatalf("golden chỉ có %d dòng", n)
	}
}

// checkURLFor trả về một URL check tương ứng với giá trị entry đã lưu (IPv6 domain cần dấu ngoặc vuông).
func checkURLFor(m MatchType, stored string) string {
	if m == MatchDomain && strings.Contains(stored, ":") {
		return "http://[" + stored + "]"
	}

	return "http://" + stored
}

func containsKey(cands []Key, k Key) bool {
	for _, c := range cands {
		if c.Hash == k.Hash && c.MatchType == k.MatchType && c.Value == k.Value {
			return true
		}
	}

	return false
}

// Các thay đổi chuẩn hóa của đợt gia cố, từng cái một. Chỉ canonicalPort đổi được giá trị đã lưu (port có số 0 đầu,
// trước đây giữ nguyên chuỗi); migration 008_url_canonical_v4 chuyển các dòng đó.
func TestParseURLHardening(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"port leading zeros", "http://evil.com:0443/a", "evil.com/a"},
		{"port leading zeros custom", "http://evil.com:08080/a", "evil.com:8080/a"},
		{"tab newline anywhere", "evil.com/\ta\n/b\r", "evil.com/a/b"},
		{"leading control chars", "\x00\x1f evil.com/a", "evil.com/a"},
		{"percent host", "http://%65vil.com/a", "evil.com/a"},
		{"percent host with userinfo and port", "http://u:p%40@%65VIL.com:8080/a", "evil.com:8080/a"},
		{"ideographic dots + www", "www。evil。com/a", "evil.com/a"},
		{"ideographic trailing dot", "evil.com。/a", "evil.com/a"},
		{"fullwidth", "ｗｗｗ．ｅｖｉｌ．ｃｏｍ/a", "evil.com/a"},
		{"stray percent", "evil.com/a%zz/%", "evil.com/a%25zz/%25"},
		{"scheme only at start", "evil.com/r?u=https://x.com", "evil.com/r?u=https%3A%2F%2Fx.com"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParseURL(tc.in)
			if err != nil || p.Full() != tc.want {
				t.Fatalf("ParseURL(%q).Full() = %q, %v; want %q", tc.in, p.Full(), err, tc.want)
			}

			again, err := ParseURL(p.Full())
			if err != nil || again.Full() != p.Full() {
				t.Fatalf("not idempotent: %q -> %q (%v)", p.Full(), again.Full(), err)
			}
		})
	}

	for _, bad := range []string{"http://evil.com:65536/a", "http://ev%2Fil.com/a", "http://ev%40il.com/a", "http://ev%zzil.com/a",
		"http://ev%3Ail.com/a", "http://ev%00il.com/a", "http://ev%il.com/a"} {
		if p, err := ParseURL(bad); err == nil {
			t.Errorf("ParseURL(%q) = %q, want error", bad, p.Full())
		}
	}
}

// Biến thể %2f giải mã không được tạo tiền tố giả: "/safe%2f..%2fevil" là "/evil" với server giải mã %2F, nên nó không
// được khớp (đặc biệt là không được khớp WHITELIST) "/safe".
func TestDecodedSlashNoFakePrefix(t *testing.T) {
	if matches(t, MatchPrefix, "goodsite.com/safe", "goodsite.com/safe%2f..%2fevil") {
		t.Fatal("tiền tố giả: /safe%2f..%2fevil bị coi là nằm dưới /safe")
	}

	if !matches(t, MatchPrefix, "goodsite.com/evil", "goodsite.com/safe%2f..%2fevil") {
		t.Fatal("/safe%2f..%2fevil chính là /evil với server giải mã %2F")
	}

	if !matches(t, MatchPrefix, "goodsite.com/a%2fb", "goodsite.com/a%2Fb/c") {
		t.Fatal("entry lưu dạng %2f vẫn phải khớp dạng gốc")
	}
}
