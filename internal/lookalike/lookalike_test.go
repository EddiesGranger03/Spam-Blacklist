package lookalike

import (
	"os"
	"path/filepath"
	"testing"
	"unicode"

	"golang.org/x/net/idna"
)

func detector(t testing.TB) *Detector {
	t.Helper()

	d, err := Load("")
	if err != nil {
		t.Fatal(err)
	}

	return d
}

// host chuẩn hóa giống normalize.ParseURL: chữ thường + punycode.
func host(t testing.TB, s string) string {
	t.Helper()

	a, err := idna.Lookup.ToASCII(s)
	if err != nil {
		t.Fatalf("ToASCII(%q): %v", s, err)
	}

	return a
}

func TestConfusableTableBasics(t *testing.T) {
	d := detector(t)

	cases := map[string]string{
		"gmail":  "grnail", // m -> rn theo confusables.txt
		"g00gle": "google",
		"paypa1": "paypal",
		"vv":     "vv",
	}

	for in, wantASCII := range cases {
		got, _ := d.appendSkeleton(nil, in)
		want, _ := d.appendSkeleton(nil, wantASCII)

		if string(got) != string(want) {
			t.Errorf("skeleton(%q)=%q, skeleton(%q)=%q: want equal", in, got, wantASCII, want)
		}
	}

	// Skeleton của các homoglyph phổ biến phải bằng chữ Latin tương ứng.
	pairs := []struct{ fake, real string }{
		{"\u0430", "a"}, // Cyrillic а
		{"\u0435", "e"}, // Cyrillic е
		{"\u043e", "o"}, // Cyrillic о
		{"\u0440", "p"}, // Cyrillic р
		{"\u0441", "c"}, // Cyrillic с
		{"\u0445", "x"}, // Cyrillic х
		{"\u03bf", "o"}, // Greek ο
		{"\u0251", "a"}, // Latin alpha ɑ
		{"\u0131", "i"}, // dotless ı
		{"0", "o"},
		{"1", "l"},
		{"rn", "m"},
		{"\u00e0", "a"}, // à: bỏ dấu
		{"\u0111", "d"}, // đ
	}

	for _, p := range pairs {
		a, _ := d.appendSkeleton(nil, p.fake)
		b, _ := d.appendSkeleton(nil, p.real)

		if string(a) != string(b) {
			t.Errorf("skeleton(%q)=%q != skeleton(%q)=%q", p.fake, a, p.real, b)
		}
	}
}

func TestLookalikeDetected(t *testing.T) {
	d := detector(t)

	cases := []struct {
		in     string
		of     string
		reason Reason
	}{
		{"gm\u0430il.com", "gmail.com", ReasonConfusable},            // Cyrillic а
		{"googl\u0435.com", "google.com", ReasonConfusable},          // Cyrillic е
		{"faceb\u043e\u043ek.com", "facebook.com", ReasonConfusable}, // Cyrillic о
		{"\u0440aypal.com", "paypal.com", ReasonConfusable},          // Cyrillic р
		{"fa\u0441ebook.com", "facebook.com", ReasonConfusable},      // Cyrillic с
		{"\u0445.com", "x.com", ReasonConfusable},                    // Cyrillic х
		{"g\u03bfogle.com", "google.com", ReasonConfusable},          // Greek ο
		{"g00gle.com", "google.com", ReasonConfusable},
		{"paypa1.com", "paypal.com", ReasonConfusable},
		{"rnomo.vn", "momo.vn", ReasonConfusable},
		{"gmail.corn", "gmail.com", ReasonConfusable}, // "m" của com -> "rn"
		{"vietc0mbank.com.vn", "vietcombank.com.vn", ReasonConfusable},
		{"vietcomb\u1ea1nk.com.vn", "vietcombank.com.vn", ReasonConfusable},   // ạ (dấu nặng)
		{"\u0430\u0440\u0440\u04cf\u0435.com", "apple.com", ReasonConfusable}, // toàn Cyrillic "аррӏе"
		{"zal\u043e.me", "zalo.me", ReasonConfusable},
		{"sh\u043epee.vn", "shopee.vn", ReasonConfusable},
		{"gm\u0430il.net", "gmail.com", ReasonConfusable}, // khác TLD
		{"g00gle.xyz", "google.com", ReasonConfusable},
		{"login-gm\u0430il.com", "gmail.com", ReasonCombo},
		{"vietc0mbank-xacthuc.com", "vietcombank.com.vn", ReasonCombo},
		{"gm\u0430il.com.evil.net", "gmail.com", ReasonSubdomain},
		{"gmail.com.evil.net", "gmail.com", ReasonSubdomain},
		{"secure.vietcombank.com.vn.evil.top", "vietcombank.com.vn", ReasonSubdomain},
		{"gm\u0430il.evil.net", "gmail.com", ReasonSubdomain},
		{"m.faceb00k.com", "facebook.com", ReasonConfusable},
	}

	for _, c := range cases {
		h := host(t, c.in)
		got := d.CheckHost(h)

		if got.Of != c.of || got.Reason != c.reason {
			t.Errorf("CheckHost(%q /* %s */) = %+v, want {%s %s}", h, c.in, got, c.of, c.reason)
		}
	}
}

// Punycode đưa thẳng vào (đã là dạng ASCII mà ParseURL trả về).
func TestLookalikePunycodeInput(t *testing.T) {
	d := detector(t)

	h := host(t, "gm\u0430il.com")
	if h[:4] != "xn--" {
		t.Fatalf("expected punycode, got %q", h)
	}

	if f := d.CheckHost(h); f.Of != "gmail.com" {
		t.Fatalf("CheckHost(%q) = %+v", h, f)
	}
}

func TestRealDomainsNotFlagged(t *testing.T) {
	d := detector(t)

	for _, dom := range DefaultDomains() {
		h := host(t, dom)
		if f := d.CheckHost(h); f.Found() {
			t.Errorf("protected domain %q flagged: %+v", h, f)
		}
	}

	clean := []string{
		"mail.google.com", "accounts.google.com", "m.facebook.com", "digibank.vietcombank.com.vn",
		"google.net", "gmail.vn", "shopee.com.my", "login-gmail.com", "zalo.com", // chữ thật, khác TLD: không phải homoglyph
		"example.com", "evil.net", "vnexpress.net", "github.io", "user.github.io", "com.vn",
		"1.2.3.4", "127.0.0.1", "2001:db8::1", "10.0.0.1",
		"b\u00f4c\u00f4ng.vn", "ti\u1ebfngvi\u1ec7t.vn", "\u65e5\u672c\u8a9e.jp", "\u043c\u043e\u0441\u043a\u0432\u0430.\u0440\u0444", // IDN hợp lệ, một script
		"office365.com", "cornell.edu", "learn.microsoft.com",
		"acb-online.vn", "vib.vn", "be.vn", // thương hiệu ngắn: chỉ bảo vệ ở mức cả domain
	}

	for _, s := range clean {
		h := s
		if a, err := idna.Lookup.ToASCII(s); err == nil {
			h = a
		}

		if f := d.CheckHost(h); f.Found() {
			t.Errorf("CheckHost(%q /* %s */) = %+v, want none", h, s, f)
		}
	}
}

func TestMixedScript(t *testing.T) {
	d := detector(t)

	for _, s := range []string{"p\u0430yment-portal.com", "b\u0430nking-xyz.vn", "\u03b1bcxyz\u0430.com"} {
		h := host(t, s)
		if f := d.CheckHost(h); f.Reason != ReasonMixedScript || f.Of != "" {
			t.Errorf("CheckHost(%q /* %s */) = %+v, want mixed_script", h, s, f)
		}
	}

	// Latin + CJK là tổ hợp được phép (UTS #39 Highly Restrictive).
	if f := d.CheckHost(host(t, "abc\u65e5\u672c.jp")); f.Found() {
		t.Errorf("Latin+Han flagged: %+v", f)
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "extra.txt")

	if err := os.WriteFile(p, []byte("# company\nmycompany.vn\n\nportal.MyBank.com.vn  # sub -> eTLD+1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	d, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}

	if f := d.CheckHost("myc0mpany.vn"); f.Of != "mycompany.vn" {
		t.Errorf("custom domain not protected: %+v", f)
	}

	if f := d.CheckHost(host(t, "myb\u0430nk.com.vn")); f.Of != "mybank.com.vn" {
		t.Errorf("custom subdomain entry not reduced to eTLD+1: %+v", f)
	}

	if !d.Protected("portal.mybank.com.vn") || d.Protected("evil.com") {
		t.Error("Protected() wrong")
	}

	if _, err := Load(filepath.Join(dir, "missing.txt")); err == nil {
		t.Error("missing file must fail")
	}

	bad := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(bad, []byte("com.vn\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Load(bad); err == nil {
		t.Error("public suffix as protected domain must fail")
	}
}

func TestNilDetector(t *testing.T) {
	var d *Detector
	if d.CheckHost("gmail.com").Found() {
		t.Fatal("nil detector must be a no-op")
	}
}

func TestDefaultListSize(t *testing.T) {
	d := detector(t)
	if d.Len() < 200 {
		t.Fatalf("default protected list has %d domains, want >= 200", d.Len())
	}
}

func TestCheckHostAllocsASCII(t *testing.T) {
	d := detector(t)

	for _, h := range []string{"example.com", "g00gle.com", "mail.google.com", "gmail.com.evil.net", "a.b.c.d.example.co.uk"} {
		// 1 = lần cấp phát 48 B bên trong publicsuffix.PublicSuffix (x/net gọi netip.ParseAddr, trả error), không phải của package này.
		if n := testing.AllocsPerRun(200, func() { d.CheckHost(h) }); n > 1 {
			t.Errorf("CheckHost(%q) allocates %.0f times per call, want <= 1", h, n)
		}
	}
}

var sink Finding

func BenchmarkCheckHost(b *testing.B) {
	d := detector(b)

	for _, bc := range []struct{ name, host string }{
		{"ascii_clean", "shop.example.com"},
		{"ascii_real", "mail.google.com"},
		{"ascii_fake", "g00gle.com"},
		{"ascii_subdomain", "secure.vietcombank.com.vn.evil.top"},
		{"ascii_long", "a.b.c.d.e.f.g.h.example.co.uk"},
		{"idn_fake", host(b, "gm\u0430il.com")},
		{"idn_clean", host(b, "ti\u1ebfngvi\u1ec7t.vn")},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				sink = d.CheckHost(bc.host)
			}
		})
	}
}

func BenchmarkLoad(b *testing.B) {
	for b.Loop() {
		if _, err := Load(""); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBuildTable: chi phí dựng bảng confusables (chạy một lần lúc khởi động).
func BenchmarkBuildTable(b *testing.B) {
	for b.Loop() {
		raw, err := parseConfusables(confusablesTxt)
		if err != nil {
			b.Fatal(err)
		}

		_ = buildTable(raw)
	}
}

// TestExtraConfusables: chữ Cyrillic/Hy Lạp mà confusables.txt xếp riêng, và số 1 thay chữ i.
func TestExtraConfusables(t *testing.T) {
	d := detector(t)

	for _, tc := range []struct {
		host, of string
		reason   Reason
	}{
		{"vietcoмbank.com.vn", "vietcombank.com.vn", ReasonConfusable},
		{"тiktok.com", "tiktok.com", ReasonConfusable},
		{"тікток.com", "tiktok.com", ReasonConfusable}, // toàn Cyrillic, không trộn script
		{"faceьook.net", "facebook.com", ReasonConfusable},
		{"faceb00κ.com", "facebook.com", ReasonConfusable},
		{"1nstagram.com", "instagram.com", ReasonConfusable},
		{"t1ktok.xyz", "tiktok.com", ReasonConfusable},
		{"login-1nstagram.com", "instagram.com", ReasonCombo},
		{"1nstagram.com.evil.net", "instagram.com", ReasonSubdomain},
		{"instagram.com", "", ""},
		{"lnstagram.com", "", ""}, // không có số 1: giữ như trước
		{"кино.com", "", ""},
		{"молоко.com", "", ""},
	} {
		if f := d.CheckHost(host(t, tc.host)); f.Of != tc.of || f.Reason != tc.reason {
			t.Errorf("%s: got %+v, want %s %s", tc.host, f, tc.of, tc.reason)
		}
	}
}

// TestProtectedVariants phủ Protected (kể cả host không có eTLD+1) và ProtectedRegistrable.
func TestProtectedVariants(t *testing.T) {
	d := detector(t)

	tests := []struct {
		name string
		f    func(string) bool
		in   string
		want bool
	}{
		{"subdomain of protected", d.Protected, "mail.google.com", true},
		{"bare suffix has no etld1", d.Protected, "com", false},
		{"empty host", d.Protected, "", false},
		{"registrable protected", d.ProtectedRegistrable, "google.com", true},
		{"registrable takes no subdomain", d.ProtectedRegistrable, "mail.google.com", false},
		{"registrable unknown", d.ProtectedRegistrable, "khong-co-that.example", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.f(tt.in); got != tt.want {
				t.Fatalf("%s(%q) = %v, want %v", tt.name, tt.in, got, tt.want)
			}
		})
	}
}

// TestUnicode kiểm tra giải mã punycode trong host, giữ nguyên path/query.
func TestUnicode(t *testing.T) {
	tests := []struct{ in, want string }{
		{"example.com/x", ""},
		{"xn--gmil-63d.com/login?a=1", "gmаil.com/login?a=1"},
		{"a.xn--gmil-63d.com", "a.gmаil.com"},
		{"xn--invalid-!!.com", ""}, // không giải mã được thì giữ nguyên -> rỗng
		{"example.com/xn--path", ""},
	}
	for _, tt := range tests {
		if got := Unicode(tt.in); got != tt.want {
			t.Errorf("Unicode(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestScriptOf phủ các nhánh: bảng commonOther, bảng unicode.Scripts và rune không xác định.
func TestScriptOf(t *testing.T) {
	if scriptOf('а') != unicode.Cyrillic {
		t.Error("Cyrillic a")
	}
	if scriptOf('ᚠ') != unicode.Runic {
		t.Error("Runic fehu")
	}
	if scriptOf(0x10FFFF) != nil {
		t.Error("noncharacter must have no script")
	}
}
