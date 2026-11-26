package urlrisk

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"vsf/internal/lookalike"
	"vsf/internal/normalize"
)

func newAnalyzer(t testing.TB) *Analyzer {
	t.Helper()

	d, err := lookalike.New(lookalike.DefaultDomains())
	if err != nil {
		t.Fatal(err)
	}

	return New(d, lookalike.DefaultDomains())
}

// assess runs the same steps as the checker: normalize, split, score.
func assess(t testing.TB, a *Analyzer, raw string) Assessment {
	t.Helper()

	p, err := normalize.ParseURL(raw)
	if err != nil {
		t.Fatalf("%s: %v", raw, err)
	}

	host, port, path, query := SplitNormalized(p.Full())

	return a.Assess(Input{Host: host, Port: port, Path: path, Query: query, Userinfo: HasUserinfo(raw)})
}

func TestAssessOnNormalizedURLs(t *testing.T) {
	a := newAnalyzer(t)

	for _, tc := range []struct {
		url    string
		level  Level
		reason string
	}{
		{"https://vnexpress.net/thoi-su", None, ""},
		{"https://www.google.com/search?q=login+verify", None, ""},
		{"https://github.com/golang/go/releases/download/v1/go.msi", None, ""},
		{"https://shopee-trungthuong.example/nhanqua", Dangerous, "brand_in_subdomain:shopee"},
		{"http://shopee.vn.trungthuong.example/nhanqua", Dangerous, "shopee.vn"},
		{"https://CDN-Files.example/Uploads/EVIL.EXE", Dangerous, "exec_path:.exe"},
		{"https://cdn-files.example/files/invoice.pdf.exe", Dangerous, "double_extension"},
		{"http://192.0.2.45/login/verify.php", Dangerous, "ip_host"},
		{"http://[2001:db8::1]/otp/xacminh", Dangerous, "ip_host"},
		{"http://google.com@evil-login.test/verify/account", Dangerous, "userinfo@"},
		{"https://bit.ly/3xYz9Ab", Suspicious, "url_shortener"},
		{"https://gmаil.com/login", Dangerous, "lookalike"},
		// Weak point 1: user content under a well-known domain is scored.
		{"https://sites.google.com/view/vietcombank-xacminh-otp", Suspicious, "credential_keywords"},
		{"https://raw.githubusercontent.com/x/y/main/setup.exe", Dangerous, "exec_path:.exe"},
		{"https://vietcombank-xacthuc.web.app/otp", Dangerous, "brand_in_subdomain"},
		{"https://docs.google.com/document/d/abc", None, ""},
		// The root of a hosting service carries its own name; a user's page under it claiming a brand is still scored.
		{"https://github.io/", None, ""},
		{"https://gitlab.io/", None, ""},
		{"https://paypal.github.io/", Dangerous, "brand_in_subdomain:paypal"},
		{"https://github-support.gitlab.io/", Dangerous, "brand_in_subdomain:github"},
		// Weak point 2: a path ending in ".com" is not an executable.
		{"https://some-blog.net/lien-he/ten@mail.com", None, ""},
		{"https://some-blog.net/r/other-site.com", None, ""},
		{"https://example.org/", None, ""},
	} {
		got := assess(t, a, tc.url)
		if got.Level != tc.level {
			t.Errorf("%s: level %s (score %.2f %v), want %s", tc.url, got.Level, got.Score, got.Reasons(), tc.level)
		}

		if tc.reason != "" && !strings.Contains(strings.Join(got.Reasons(), " "), tc.reason) {
			t.Errorf("%s: reasons %v lack %q", tc.url, got.Reasons(), tc.reason)
		}
	}
}

func TestTrustedIsMarked(t *testing.T) {
	a := newAnalyzer(t)
	if got := assess(t, a, "https://accounts.google.com/signin"); !got.Trusted || got.Level != None {
		t.Fatalf("%+v", got)
	}

	if got := assess(t, a, "https://sites.google.com/view/x"); got.Trusted {
		t.Fatalf("user content must not be trusted: %+v", got)
	}
}

// Length, digits and hyphens of an "xn--" label come from the encoding, so they are not signals; the other labels of the
// same host still count.
func TestPunycodeLabelsHaveNoShapeSignals(t *testing.T) {
	a := newAnalyzer(t)

	// Real names from the Tranco top 1M that the shape signals pushed to Dangerous.
	for _, raw := range []string{"xn--18-3qi3cza3b2a2dxc4b9a.com", "xn--80ae9b7b.xn--p1ai", "xn--2030-43dmm7ajlhyqa8bq7n.xn--p1ai",
		"xn--h-k9tybb8g5ivhkczry701afhpm4sru6d.net"} {
		got := assess(t, a, raw)
		if reasons := strings.Join(got.Reasons(), " "); got.Level != Suspicious || reasons != "punycode(+0.40)" {
			t.Errorf("%s: %s %.2f %v", raw, got.Level, got.Score, reasons)
		}
	}

	for raw, want := range map[string]string{
		"xn--bcher-kva.pay-now-for-free.com":                      "many_hyphens",
		"xn--bcher-kva.a-b-c.example":                             "hyphens",
		"xn--bcher-kva.shop123456.com":                            "many_digits",
		"xn--bcher-kva." + strings.Repeat("abcdefgh.", 5) + "com": "long_host",
	} {
		if got := assess(t, a, raw); !slices.ContainsFunc(got.Reasons(), func(r string) bool { return strings.HasPrefix(r, want+"(") }) {
			t.Errorf("%s: reasons %v lack %s", raw, got.Reasons(), want)
		}
	}
}

// The automaton must agree with strings.Contains on every input.
func TestMatcherAgreesWithContains(t *testing.T) {
	words := append(append([]string(nil), credentialWords...), promoWords...)
	m := newMatcher(words)
	alphabet := []string{"a", "c", "e", "g", "i", "k", "l", "n", "o", "t", "u", "v", "x", "-", ".", "/", "Z", "ạ"}
	rng := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- reproducible test data

	for range 20000 {
		var b strings.Builder

		for range rng.IntN(8) {
			if rng.IntN(3) == 0 {
				w := words[rng.IntN(len(words))]
				b.WriteString(w[rng.IntN(len(w)):])
				b.WriteString(w[:rng.IntN(len(w)+1)])
			} else {
				b.WriteString(alphabet[rng.IntN(len(alphabet))])
			}
		}

		s := b.String()

		var got wordSet

		m.find(s, &got)

		for i, w := range words {
			want := strings.Contains(strings.ToLower(s), w)
			if has := got[i>>6]&(1<<(i&63)) != 0; has != want {
				t.Fatalf("%q word %q: got %v want %v", s, w, has, want)
			}
		}
	}
}

func TestSplitNormalized(t *testing.T) {
	for in, want := range map[string][4]string{
		"a.com":                  {"a.com", "", "", ""},
		"a.com:8080/x/y?q=1&r=/": {"a.com", "8080", "/x/y", "q=1&r=/"},
		"a.com?x=a/b:c":          {"a.com", "", "", "x=a/b:c"},
		"[2001:db8::1]/p":        {"2001:db8::1", "", "/p", ""},
		"[2001:db8::1]:8443":     {"2001:db8::1", "8443", "", ""},
	} {
		h, p, path, q := SplitNormalized(in)
		if got := [4]string{h, p, path, q}; got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
}

func TestHasUserinfo(t *testing.T) {
	for in, want := range map[string]bool{
		"https://a@b.com/": true, "http://user:pw@b.com": true, "a@b.com/x": true,
		"https://b.com/x@y": false, "https://b.com/?mail=a@b.com": false, "https://b.com#a@c": false, "b.com": false,
	} {
		if got := HasUserinfo(in); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
}

// A URL with no signal must not allocate beyond the public-suffix lookups.
func TestCleanURLAllocations(t *testing.T) {
	a := newAnalyzer(t)
	in := Input{Host: "tin-tuc.vnexpress.net", Path: "/thoi-su/bai-viet-123456.html", Query: "page=2", HasLook: true}

	if n := testing.AllocsPerRun(200, func() { a.Assess(in) }); n > 2 {
		t.Fatalf("clean URL allocates %v times", n)
	}
}

func TestHostileInputStaysBounded(t *testing.T) {
	a := newAnalyzer(t)
	host := strings.Repeat("a.", 400) + "example.com"

	got := a.Assess(Input{Host: host, Path: "/" + strings.Repeat("login", 400)})
	if got.Level == None || got.Score > 1 || len(got.Reasons()) > 20 || slices.ContainsFunc(got.Reasons(), func(s string) bool { return len(s) > 300 }) {
		t.Fatalf("%+v", got.Reasons())
	}
}

func BenchmarkAssess(b *testing.B) {
	a := newAnalyzer(b)

	for name, raw := range map[string]string{
		"clean":   "https://tin-tuc.vnexpress.net/thoi-su/bai-viet-123456.html?page=2",
		"trusted": "https://accounts.google.com/signin?hl=vi",
		"risky":   "https://shopee-trungthuong-2026.xyz/nhanqua/xacminh?otp=1",
		"long":    "https://abc.example.org/" + strings.Repeat("segment/", 120) + "x?q=" + strings.Repeat("v", 600),
	} {
		p, err := normalize.ParseURL(raw)
		if err != nil {
			b.Fatal(err)
		}

		full := p.Full()
		host, _, _, _ := SplitNormalized(full)
		look := a.det.CheckHost(host)

		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				h, port, path, q := SplitNormalized(full)
				a.Assess(Input{Host: h, Port: port, Path: path, Query: q, Userinfo: HasUserinfo(raw), Look: look, HasLook: true})
			}
		})
	}
}
