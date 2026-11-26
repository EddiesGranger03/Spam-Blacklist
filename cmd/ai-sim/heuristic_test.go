package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func newTestAnalyzer(t *testing.T) *Analyzer {
	t.Helper()

	a, err := NewAnalyzer()
	if err != nil {
		t.Fatal(err)
	}

	return a
}

func malicious(v string) bool { return v == vScam || v == vPhishing || v == vMalware }

func TestAnalyzeTable(t *testing.T) {
	a := newTestAnalyzer(t)

	tests := []struct {
		name, url, verdict, signal string // signal: substring that must appear in the reason ("" = none)
	}{
		{"protected domain", "https://www.google.com/search?q=x", vSafe, "protected"},
		{"protected subdomain login", "https://accounts.google.com/signin", vSafe, "protected"},
		{"plain unknown site", "https://vnexpress.net/", vSafe, ""},
		{"login word alone is not enough", "https://some-blog.net/login", vSafe, ""},
		{"promo scam keywords", "https://khuyenmai-trungthuong.test/nhanqua", vScam, "scam_keywords"},
		{"brand in subdomain + promo", "http://shopee.vn.trungthuong.example/nhanqua", vPhishing, "shopee.vn"},
		{"brand glued + credential words", "https://vietcombank-xacthuc-otp.example/verify", vPhishing, "brand_in_subdomain"},
		{"brand glued only is just suspicious", "https://paypal-support.example/", vSuspicious, "brand_in_subdomain:paypal.com"},
		{"IP host with login", "http://192.0.2.45/login/verify.php", vPhishing, "ip_host"},
		{"decimal IP host", "http://3232235777/login/verify", vPhishing, "ip_host"},
		{"hex IP host", "http://0xC0A80101/account/confirm", vPhishing, "ip_host"},
		{"IPv6 host", "http://[2001:db8::1]/otp/xacminh", vPhishing, "ip_host"},
		{"userinfo trick", "http://google.com@evil-login.test/verify/account", vPhishing, "userinfo@"},
		{"exe on unknown domain", "https://cdn-files.example/uploads/evil.exe", vMalware, "exec_path:.exe"},
		{"apk", "https://softdl.test/crack/setup.apk", vMalware, "exec_path:.apk"},
		{"scr", "https://x.example/a/b.scr", vMalware, "exec_path:.scr"},
		{"double extension is stronger", "https://cdn-files.example/files/invoice.pdf.exe", vMalware, "double_extension"},
		{"exe on trusted domain is fine", "https://github.com/golang/go/releases/download/go1.22.0/go.msi", vSafe, "protected"},
		{"url shortener only", "https://bit.ly/3xYz9Ab", vSuspicious, "url_shortener"},
		{"risky tld + hyphens", "https://my-new-shop-2026.xyz/", vSuspicious, "risky_tld"},
		{"punycode host", "https://xn--80ak6aa92e.com/", vPhishing, "punycode"},
		{"cyrillic homoglyph", "https://gmаil.test/", vPhishing, "lookalike"},
		{"digit homoglyph", "https://g00gle.test/", vPhishing, "lookalike"},
		{"no scheme", "khuyenmai-trungthuong-2026.test/", vScam, "scam_keywords"},
		{"clean root of poisoned domain", "https://cdn-files.example/", vSafe, ""},
		{"garbage", "http://", vSuspicious, "cannot parse"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := a.Analyze(tc.url)
			if d.Verdict != tc.verdict {
				t.Fatalf("verdict = %s (score %.2f, %s), want %s", d.Verdict, d.Score, d.Reason, tc.verdict)
			}

			if tc.signal != "" && !strings.Contains(d.Reason, tc.signal) {
				t.Fatalf("reason %q lacks %q", d.Reason, tc.signal)
			}

			if d.Confidence < 0 || d.Confidence > 1 || len(d.Reason) > 1000 {
				t.Fatalf("bad confidence/reason: %v %d", d.Confidence, len(d.Reason))
			}
		})
	}
}

func TestDecideMonotonicAndBounded(t *testing.T) {
	lo := decide([]Signal{{Name: "a", Weight: 0.2}})
	hi := decide([]Signal{{Name: "a", Weight: 0.2}, {Name: "b", Weight: 0.3, Cat: vScam}})

	if hi.Score <= lo.Score {
		t.Fatalf("more signals must not lower the score: %v <= %v", hi.Score, lo.Score)
	}

	huge := decide([]Signal{{Name: "a", Weight: 0.9, Cat: vMalware}, {Name: "b", Weight: 0.9, Cat: vPhishing}, {Name: "c", Weight: 0.9, Cat: vScam}})
	if huge.Score > 1 || huge.Confidence > 0.99 {
		t.Fatalf("out of bounds: %+v", huge)
	}

	if huge.Verdict != vMalware {
		t.Fatalf("tie must prefer malware, got %s", huge.Verdict)
	}
}

// TestDatasetMatchesSections keeps testdata/urls.txt honest: every section's expectation must hold for the heuristic.
func TestDatasetMatchesSections(t *testing.T) {
	f, err := os.Open("testdata/urls.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	exp, err := parseExpectations(f)
	if err != nil {
		t.Fatal(err)
	}

	a := newTestAnalyzer(t)
	total := len(exp.blocked) + len(exp.clean) + len(exp.suspicious) + len(exp.lookalike)

	if total < 190 {
		t.Fatalf("dataset has only %d URLs", total)
	}

	check := func(section string, urls []string, ok func(string) bool) {
		for _, u := range urls {
			if d := a.Analyze(u); !ok(d.Verdict) {
				t.Errorf("[%s] %s -> %s (%s)", section, u, d.Verdict, d.Reason)
			}
		}
	}

	check("blocked", exp.blocked, malicious)
	check("clean", exp.clean, func(v string) bool { return v == vSafe })
	check("suspicious", exp.suspicious, func(v string) bool { return v == vSuspicious })
	check("lookalike", exp.lookalike, func(v string) bool { return v == vPhishing })

	// The dataset must not contain a real scam host: only reserved names, documentation IPs or well-known sites.
	all := slices.Concat(exp.blocked, exp.lookalike)
	for _, u := range all {
		h := parseLoose(u).host
		if isIPHost(h) {
			if !strings.HasPrefix(h, "192.0.2.") && !strings.HasPrefix(h, "198.51.100.") && !strings.HasPrefix(h, "2001:db8:") &&
				h != "3232235777" && h != "0xc0a80101" {
				t.Errorf("non-documentation IP in blocked section: %s", u)
			}

			continue
		}

		if strings.HasPrefix(h, "xn--") && strings.HasSuffix(h, ".com") {
			continue // the one IDN sample of apple.com (public Unicode example); never fetched
		}

		if !strings.HasSuffix(h, ".test") && !strings.HasSuffix(h, ".example") {
			t.Errorf("blocked/lookalike host must end in .test or .example: %s", u)
		}
	}
}
