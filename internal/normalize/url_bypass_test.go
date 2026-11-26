package normalize

import (
	"strings"
	"testing"
)

// matches cho biết entry (type url, match_type m, giá trị thô entry) có khớp URL check hay không, đi đúng đường của
// production: NormalizeEntry phía admin, Candidates phía check, so hash + match_type + value như store.FindMatches.
func matches(t *testing.T, m MatchType, entry, check string) bool {
	t.Helper()

	k, err := NormalizeEntry(TypeURL, m, entry, "VN")
	if err != nil {
		t.Fatalf("NormalizeEntry(%s, %q): %v", m, entry, err)
	}

	_, cands, err := Candidates(TypeURL, check, "VN")
	if err != nil {
		t.Fatalf("Candidates(%q): %v", check, err)
	}

	for _, c := range cands {
		if c.Hash == k.Hash && c.MatchType == k.MatchType && c.Value == k.Value {
			return true
		}
	}

	return false
}

// Bộ test tấn công/lách cho entry prefix: mọi cách viết khác của cùng đường dẫn (hoặc đường dẫn con) mà trình duyệt
// hoặc server phổ biến coi là cùng tài nguyên phải bị chặn; đường dẫn khác thật sự thì không.
func TestPrefixEntryBypassAttempts(t *testing.T) {
	const entry = "luadao.com/x"

	block := []struct{ name, url string }{
		{"exact path", "luadao.com/x"},
		{"child", "luadao.com/x/y"},
		{"deep child", "https://luadao.com/x/a/b/c/d"},
		{"upper case path", "luadao.com/X"},
		{"upper case host", "LUADAO.COM/x"},
		{"trailing slash", "luadao.com/x/"},
		{"double slash before", "luadao.com//x"},
		{"double slash after", "luadao.com/x//y"},
		{"dot segment", "luadao.com/./x"},
		{"dot dot", "luadao.com/a/../x"},
		{"dot dot above root", "luadao.com/../../x"},
		{"encoded dot dot", "luadao.com/a/%2e%2E/x"},
		{"percent unreserved", "luadao.com/%78"},
		{"percent unreserved upper", "luadao.com/%58"},
		{"query", "luadao.com/x?q=1"},
		{"fragment", "luadao.com/x#frag"},
		{"query and fragment", "luadao.com/x/?q=1#frag"},
		{"https scheme", "https://luadao.com/x"},
		{"upper scheme", "HTTPS://luadao.com/x"},
		{"scheme one slash", "http:/luadao.com/x"},
		{"scheme many slashes", "https:////luadao.com/x"},
		{"scheme relative", "//luadao.com/x"},
		{"backslashes", `http:\\luadao.com\x\y`},
		{"port 443", "https://luadao.com:443/x"},
		{"port 80", "http://luadao.com:80/x"},
		{"port 443 on http", "http://luadao.com:443/x"},
		{"port with leading zeros", "https://luadao.com:0443/x"},
		{"port 80 with leading zeros", "http://luadao.com:00080/x"},
		{"empty port", "http://luadao.com:/x"},
		{"custom port", "http://luadao.com:8080/x"},
		{"userinfo", "user@luadao.com/x"},
		{"userinfo password", "http://user:pass@luadao.com/x"},
		{"fake host in userinfo", "http://google.com@luadao.com/x"},
		{"www", "www.luadao.com/x"},
		{"www upper", "WWW.LUADAO.COM/x"},
		{"trailing dot host", "luadao.com./x"},
		{"fullwidth host", "ｌｕａｄａｏ．ｃｏｍ/x"},
		{"ideographic full stop", "luadao。com/x"},
		{"ideographic full stop www", "www。luadao。com/x"},
		{"ideographic trailing dot", "luadao.com。/x"},
		{"percent encoded host", "http://%6cuadao.com/x"},
		{"path param", "luadao.com/x;jsessionid=1"},
		{"path param child", "luadao.com/x;a=b/y"},
		{"tracking query", "luadao.com/x?utm_source=fb"},
		{"leading/trailing spaces", "  luadao.com/x  "},
		{"tab inside", "luadao.com/\tx"},
		{"newline inside", "luadao.com/x\n/y"},
		{"CR inside host", "lua\rdao.com/x"},
		{"encoded slash child (nginx decodes %2F)", "luadao.com/x%2Fy"},
		{"encoded slash prefix", "luadao.com/%2Fx"},
		{"encoded slash trailing", "luadao.com/x%2F"},
		{"deep url beyond depth limit", "luadao.com/x" + strings.Repeat("/a", 40)},
		{"very long url", "luadao.com/x/" + strings.Repeat("b", 2000)},
		{"no scheme, url in query", "luadao.com/x?u=https://a.com"},
		{"no scheme, url in path", "luadao.com/x/http://a.com"},
		{"no scheme, url in fragment", "luadao.com/x#http://a"},
		{"stray percent in child", "luadao.com/x/%zz"},
		{"stray percent at end", "luadao.com/x/%"},
		{"stray percent in query", "luadao.com/x?a=%"},
	}

	for _, tc := range block {
		t.Run("block/"+tc.name, func(t *testing.T) {
			if !matches(t, MatchPrefix, entry, tc.url) {
				t.Errorf("LÁCH ĐƯỢC: prefix %q không chặn %q", entry, tc.url)
			}
		})
	}

	allow := []struct{ name, url string }{
		{"sibling with same start", "luadao.com/xy"},
		{"other path", "luadao.com/y"},
		{"root", "luadao.com"},
		{"root slash", "luadao.com/"},
		{"x only in query", "luadao.com/?x"},
		{"x only in fragment", "luadao.com/#/x"},
		{"dot dot leaves x", "luadao.com/x/../y"},
		{"other host", "luadao.org/x"},
		{"subdomain (prefix is host-exact)", "m.luadao.com/x"},
		{"suffix host", "notluadao.com/x"},
		{"host only in userinfo", "http://luadao.com@evil.com/x"},
		{"host in path", "evil.com/luadao.com/x"},
		{"x as file extension", "luadao.com/x.html"},
		{"encoded slash not a boundary for xy", "luadao.com/xy%2Fz"},
	}

	for _, tc := range allow {
		t.Run("allow/"+tc.name, func(t *testing.T) {
			if matches(t, MatchPrefix, entry, tc.url) {
				t.Errorf("CHẶN NHẦM: prefix %q chặn %q", entry, tc.url)
			}
		})
	}
}

// Entry prefix nhập bằng IP (kể cả cách viết IP kiểu cũ) phải chặn mọi cách viết của cùng địa chỉ.
func TestPrefixEntryOnIPHost(t *testing.T) {
	for _, entry := range []string{"127.0.0.1/x", "0x7f000001/x", "2130706433/x"} {
		for _, url := range []string{"http://127.0.0.1/x/y", "http://2130706433/x", "http://0x7f.0.0.1/X", "http://0177.0.0.01/x",
			"http://[::ffff:127.0.0.1]/x", "http://127.1/x", "http://127.0.0.1.:443/x"} {
			if !matches(t, MatchPrefix, entry, url) {
				t.Errorf("LÁCH ĐƯỢC: prefix %q không chặn %q", entry, url)
			}
		}

		if matches(t, MatchPrefix, entry, "http://127.0.0.2/x") {
			t.Errorf("CHẶN NHẦM: prefix %q chặn IP khác", entry)
		}
	}

	if !matches(t, MatchPrefix, "[2001:DB8::1]/x", "http://[2001:db8:0:0::1]/x/y") {
		t.Error("LÁCH ĐƯỢC: IPv6 viết khác")
	}
}

// Entry nhập bằng tên miền Unicode và URL check bằng punycode (và ngược lại) phải khớp nhau.
func TestPrefixEntryIDN(t *testing.T) {
	pairs := [][2]string{
		{"bücher.de/x", "http://xn--bcher-kva.de/x/y"},
		{"xn--bcher-kva.de/x", "BÜCHER.DE/X"},
		{"bücher.de/x", "www.bücher.de/x"},
		{"bücher.de/x", "ｂüｃｈｅｒ．ｄｅ/x"},
	}

	for _, p := range pairs {
		if !matches(t, MatchPrefix, p[0], p[1]) {
			t.Errorf("LÁCH ĐƯỢC: prefix %q không chặn %q", p[0], p[1])
		}
	}

	if matches(t, MatchPrefix, "bücher.de/x", "bucher.de/x") {
		t.Error("CHẶN NHẦM: bücher.de và bucher.de là hai tên miền khác nhau")
	}
}

// Entry exact: khớp đúng URL (sau chuẩn hóa) chứ không khớp đường dẫn con hay anh em. Query được chuẩn hóa: bỏ tham số
// theo dõi (utm_*, fbclid, ...), sắp xếp theo tên; fragment luôn bị bỏ. Entry exact KHÔNG có query khớp path đó với
// mọi query (thêm "?x=1" vẫn tải đúng file); entry exact CÓ query chỉ khớp đúng bộ query đó.
func TestExactEntryBypassAttempts(t *testing.T) {
	const entry = "goodsite.com/uploads/evil.exe"

	for _, url := range []string{
		"goodsite.com/uploads/evil.exe",
		"https://www.GOODSITE.com:443/Uploads//evil.exe",
		"goodsite.com/uploads/./evil.exe#x",
		"goodsite.com/uploads/evil.exe?utm_source=x",
		"goodsite.com/uploads/evil.exe?",
		"goodsite.com/uploads/evil.exe?download=1",
		"goodsite.com/uploads/evil.exe/",
		"goodsite.com/uploads%2Fevil.exe",
		"goodsite.com/%75ploads/evil.exe",
		"http://goodsite.com:8080/uploads/evil.exe",
	} {
		if !matches(t, MatchExact, entry, url) {
			t.Errorf("LÁCH ĐƯỢC: exact %q không chặn %q", entry, url)
		}
	}

	for _, url := range []string{
		"goodsite.com",
		"goodsite.com/uploads",
		"goodsite.com/uploads/evil.exe/more",
		"goodsite.com/uploads/evil.exe2",
		"goodsite.com/uploads/good.exe",
		"cdn.goodsite.com/uploads/evil.exe",
	} {
		if matches(t, MatchExact, entry, url) {
			t.Errorf("CHẶN NHẦM: exact %q chặn %q", entry, url)
		}
	}

	// Exact có query: thứ tự tham số và tham số theo dõi không quan trọng; giá trị khác hoặc thiếu tham số thì không khớp.
	const withQuery = "shop.com/item?id=5&ref=a"
	for _, url := range []string{"shop.com/item?ref=a&id=5", "shop.com/item?id=5&ref=a&utm_medium=x#top", "SHOP.com/ITEM?id=5&ref=a"} {
		if !matches(t, MatchExact, withQuery, url) {
			t.Errorf("LÁCH ĐƯỢC: exact %q không chặn %q", withQuery, url)
		}
	}

	for _, url := range []string{"shop.com/item", "shop.com/item?id=6&ref=a", "shop.com/item?id=5", "shop.com/item?ID=5&ref=a"} {
		if matches(t, MatchExact, withQuery, url) {
			t.Errorf("CHẶN NHẦM: exact %q chặn %q", withQuery, url)
		}
	}
}

// Domain sạch + một đường dẫn độc: entry exact/prefix trên đường dẫn đó chỉ chặn đường dẫn đó, KHÔNG chặn cả domain;
// entry domain thì chặn mọi path và mọi subdomain.
func TestCleanDomainBadPath(t *testing.T) {
	for _, m := range []MatchType{MatchExact, MatchPrefix} {
		if !matches(t, m, "goodsite.com/uploads/evil.exe", "https://goodsite.com/uploads/evil.exe") {
			t.Errorf("%s: không chặn đường dẫn độc", m)
		}

		for _, clean := range []string{"goodsite.com", "goodsite.com/", "goodsite.com/about", "goodsite.com/uploads/ok.png", "mail.goodsite.com"} {
			if matches(t, m, "goodsite.com/uploads/evil.exe", clean) {
				t.Errorf("%s: chặn nhầm cả domain sạch qua %q", m, clean)
			}
		}
	}

	if !matches(t, MatchPrefix, "goodsite.com/uploads/evil", "goodsite.com/uploads/evil/v2/a.exe") {
		t.Error("prefix thư mục độc không chặn file bên trong")
	}

	for _, url := range []string{"luadao.com", "luadao.com/anything/deep?q=1", "a.b.luadao.com/x", "WWW.luadao.com"} {
		if !matches(t, MatchDomain, "luadao.com", url) {
			t.Errorf("domain luadao.com không chặn %q", url)
		}
	}

	for _, url := range []string{"notluadao.com", "luadao.com.vn", "luadao.co"} {
		if matches(t, MatchDomain, "luadao.com", url) {
			t.Errorf("domain luadao.com chặn nhầm %q", url)
		}
	}
}

// Số khóa ứng viên phải bị chặn trên: URL 2048 ký tự với ~1000 tầng path hoặc host ~120 nhãn không được sinh hàng nghìn
// khóa (mỗi khóa là một lần tra Bloom + một phần tử trong truy vấn DB và tốn bộ nhớ O(độ dài^2)).
func TestCandidatesAreBounded(t *testing.T) {
	deep := "evil.com" + strings.Repeat("/a", 1000)

	_, keys, err := Candidates(TypeURL, deep, "VN")
	if err != nil {
		t.Fatal(err)
	}

	if len(keys) > maxURLCandidates {
		t.Fatalf("URL sâu sinh %d khóa, giới hạn %d", len(keys), maxURLCandidates)
	}

	slashy := "evil.com/" + strings.Repeat("a%2F", 500)

	_, keys, err = Candidates(TypeURL, slashy, "VN")
	if err != nil {
		t.Fatal(err)
	}

	if len(keys) > maxURLCandidates {
		t.Fatalf("URL nhiều %%2F sinh %d khóa, giới hạn %d", len(keys), maxURLCandidates)
	}

	host := strings.Repeat("a.", 120) + "evil.com"

	_, keys, err = Candidates(TypeURL, host, "VN")
	if err != nil {
		t.Fatal(err)
	}

	if len(keys) > maxURLCandidates {
		t.Fatalf("host nhiều nhãn sinh %d khóa, giới hạn %d", len(keys), maxURLCandidates)
	}

	// Khóa exact luôn đứng đầu (checker dùng keys[0] làm khóa cache).
	if keys[0].MatchType != MatchExact {
		t.Fatalf("keys[0] phải là exact, được %s", keys[0].MatchType)
	}
}

// Giới hạn độ sâu an toàn vì nó áp dụng cho CẢ HAI phía: entry prefix sâu hơn MaxPathDepth bị từ chối khi tạo, nên mọi
// entry prefix đã lưu đều có tầng <= MaxPathDepth, và Candidates luôn sinh đủ các tầng đó cho mọi URL dù sâu đến đâu.
func TestPathDepthLimitIsSound(t *testing.T) {
	segs := make([]string, MaxPathDepth)
	for i := range segs {
		segs[i] = "s"
	}

	deepest := "evil.com/" + strings.Join(segs, "/")

	if !matches(t, MatchPrefix, deepest, deepest+strings.Repeat("/z", 100)) {
		t.Fatal("entry prefix ở đúng tầng giới hạn phải chặn URL sâu hơn")
	}

	if _, err := NormalizeEntry(TypeURL, MatchPrefix, deepest+"/s", "VN"); err == nil {
		t.Fatal("entry prefix sâu hơn giới hạn phải bị từ chối (nếu không nó sẽ không bao giờ khớp)")
	}

	// Entry exact thì không giới hạn tầng: khóa exact luôn được sinh.
	if !matches(t, MatchExact, deepest+strings.Repeat("/z", 50), deepest+strings.Repeat("/Z", 50)+"/") {
		t.Fatal("entry exact sâu phải khớp")
	}

	// Entry domain sâu hơn giới hạn bị từ chối; domain ở đúng giới hạn khớp mọi subdomain sâu hơn.
	labels := strings.Repeat("d.", MaxDomainDepth)

	if !matches(t, MatchDomain, labels+"evil.com", strings.Repeat("q.", 50)+labels+"evil.com/x") {
		t.Fatal("entry domain ở đúng giới hạn phải chặn subdomain sâu hơn")
	}

	if _, err := NormalizeEntry(TypeURL, MatchDomain, "d."+labels+"evil.com", "VN"); err == nil {
		t.Fatal("entry domain sâu hơn giới hạn phải bị từ chối")
	}
}

// FuzzParseURL: với mọi đầu vào, ParseURL không panic; nếu hợp lệ thì dạng chuẩn là điểm bất động (giá trị đã lưu giữ
// nguyên khi chuẩn hóa lại), Candidates không vượt maxURLCandidates, keys[0] là exact, và entry exact/prefix tạo từ chính
// URL đó khớp lại URL đó. `go test` chỉ chạy seed; chạy fuzz thật: go test ./internal/normalize -fuzz FuzzParseURL.
func FuzzParseURL(f *testing.F) {
	for _, s := range []string{"luadao.com/x", "http://u@WWW.Evil.com:0443/A/./b/../%2Fc;p?utm_source=1&b=2&a=1#f",
		"ｌｕａｄａｏ。com/x", "http://%6cuadao.com/x%zz", "0x7f.1/a//b", "[::ffff:1.2.3.4]:8080/x", "evil.com/a%2f..%2fb",
		"luadao.com/x?u=https://a", "\tluadao.com/\nx"} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		p, err := ParseURL(raw)
		if err != nil {
			return
		}

		if len(p.Full()) > MaxURLLength {
			// Dạng chuẩn dài hơn giới hạn đầu vào: check vẫn chạy, nhưng NormalizeEntry từ chối lưu nó làm entry.
			if _, err := NormalizeEntry(TypeURL, MatchExact, raw, "VN"); err == nil {
				t.Fatal("entry có dạng chuẩn quá dài phải bị từ chối")
			}

			return
		}

		again, err := ParseURL(p.Full())
		if err != nil || again.Full() != p.Full() {
			t.Fatalf("not idempotent: %q -> %q -> %q (%v)", raw, p.Full(), again.Full(), err)
		}

		_, keys, err := Candidates(TypeURL, raw, "VN")
		if err != nil {
			t.Fatalf("ParseURL ok nhưng Candidates lỗi: %v", err)
		}

		if len(keys) > maxURLCandidates || keys[0].MatchType != MatchExact || keys[0].Value != p.Full() {
			t.Fatalf("%q: %d khóa, keys[0]=%+v", raw, len(keys), keys[0])
		}

		if !containsKey(keys, MakeKey(TypeURL, MatchExact, p.Full())) {
			t.Fatal("thiếu khóa exact")
		}

		if p.Query == "" && pathDepth(p.Path) <= MaxPathDepth && !containsKey(keys, MakeKey(TypeURL, MatchPrefix, p.Host()+p.Path)) {
			t.Fatalf("%q: thiếu khóa prefix của chính nó", raw)
		}
	})
}
