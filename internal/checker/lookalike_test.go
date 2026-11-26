package checker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	dto "github.com/prometheus/client_model/go"

	"vsf/internal/lookalike"
	"vsf/internal/metrics"
	"vsf/internal/model"
	"vsf/internal/normalize"
)

// lookalikeCount đọc vsf_check_lookalike_total{reason} (không cần thư viện testutil).
func lookalikeCount(reason string) float64 {
	var m dto.Metric

	_ = metrics.CheckLookalike.WithLabelValues(reason).Write(&m)

	return m.GetCounter().GetValue()
}

func lookalikeChecker(t *testing.T, f Filter, fd *fakeFinder) *Checker {
	t.Helper()

	d, err := lookalike.Load("")
	if err != nil {
		t.Fatal(err)
	}

	ck := newChecker(f, newMemCache(), fd)
	ck.SetLookalike(d)

	return ck
}

// Tín hiệu có trên đường Bloom-âm (phổ biến nhất), không chạm DB, và không đổi quyết định.
func TestLookalikeSignalOnBloomNegative(t *testing.T) {
	fd := &fakeFinder{}
	ck := lookalikeChecker(t, fakeFilter{false}, fd)
	before := lookalikeCount("confusable")

	res, err := ck.Check(context.Background(), normalize.TypeURL, "https://gmаil.com/login")
	if err != nil {
		t.Fatal(err)
	}

	if res.Blacklisted || res.Whitelisted || res.LookalikeOf != "gmail.com" || res.LookalikeReason != "confusable" {
		t.Fatalf("res=%+v", res)
	}

	if fd.calls.Load() != 0 {
		t.Fatal("lookalike must not trigger a DB lookup")
	}

	if got := lookalikeCount("confusable"); got != before+1 {
		t.Fatalf("vsf_check_lookalike_total{reason=confusable} = %v, want %v", got, before+1)
	}
}

// Khớp BLACKLIST: vẫn blacklisted, kèm tín hiệu (cả lần đầu từ DB lẫn lần sau từ cache).
func TestLookalikeKeepsBlacklistDecision(t *testing.T) {
	fd := &fakeFinder{entries: []model.Entry{{ID: 7, Type: "url", MatchType: "domain", Value: "xn--gmil-63d.com",
		Category: "phishing", RiskScore: 90, Status: model.StatusBlacklist}}}
	ck := lookalikeChecker(t, fakeFilter{true}, fd)

	for i := range 2 {
		res, err := ck.Check(context.Background(), normalize.TypeURL, "gm\u0430il.com")
		if err != nil {
			t.Fatal(err)
		}

		if !res.Blacklisted || res.Match == nil || res.Match.EntryID != 7 || res.LookalikeOf != "gmail.com" {
			t.Fatalf("call %d: res=%+v", i, res)
		}
	}

	if fd.calls.Load() != 1 {
		t.Fatalf("second call should hit cache, DB calls=%d", fd.calls.Load())
	}
}

// Khớp WHITELIST: admin đã xác nhận domain, nên bỏ tín hiệu.
func TestLookalikeClearedOnWhitelist(t *testing.T) {
	fd := &fakeFinder{entries: []model.Entry{{ID: 3, Type: "url", MatchType: "domain", Value: "g00gle.com",
		Category: "partner", Status: model.StatusWhitelist}}}
	ck := lookalikeChecker(t, fakeFilter{true}, fd)

	res, err := ck.Check(context.Background(), normalize.TypeURL, "g00gle.com")
	if err != nil {
		t.Fatal(err)
	}

	if !res.Whitelisted || res.LookalikeOf != "" || res.LookalikeReason != "" {
		t.Fatalf("res=%+v", res)
	}
}

func TestLookalikeNotForRealDomainsPhonesOrIPs(t *testing.T) {
	ck := lookalikeChecker(t, fakeFilter{false}, &fakeFinder{})

	cases := []struct {
		typ normalize.Type
		v   string
	}{
		{normalize.TypeURL, "https://mail.google.com/mail/u/0"},
		{normalize.TypeURL, "gmail.com"},
		{normalize.TypeURL, "http://1.2.3.4/login"},
		{normalize.TypeURL, "http://[2001:db8::1]:8080/x"},
		{normalize.TypeURL, "https://vietcombank.com.vn:8443/ib"},
		{normalize.TypePhone, "0901234567"},
	}

	for _, c := range cases {
		res, err := ck.Check(context.Background(), c.typ, c.v)
		if err != nil {
			t.Fatalf("%s: %v", c.v, err)
		}

		if res.LookalikeOf != "" || res.LookalikeReason != "" {
			t.Errorf("%s flagged: %+v", c.v, res)
		}
	}
}

// Không cấu hình detector (mặc định của New) thì không có tín hiệu: hành vi cũ giữ nguyên.
func TestLookalikeDisabledByDefault(t *testing.T) {
	ck := newChecker(fakeFilter{false}, newMemCache(), &fakeFinder{})

	res, err := ck.Check(context.Background(), normalize.TypeURL, "gm\u0430il.com")
	if err != nil || res.LookalikeReason != "" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

// Trường mới là omitempty: JSON của kết quả không có tín hiệu giữ nguyên như trước.
func TestLookalikeJSONOmitEmpty(t *testing.T) {
	b, _ := json.Marshal(Result{Type: "url", Input: "example.com", Normalized: "example.com"})
	if strings.Contains(string(b), "lookalike") {
		t.Fatalf("unexpected lookalike fields: %s", b)
	}

	b, _ = json.Marshal(Result{Type: "url", LookalikeOf: "gmail.com", LookalikeReason: "confusable"})
	if !strings.Contains(string(b), `"lookalike_of":"gmail.com","lookalike_reason":"confusable"`) {
		t.Fatalf("missing lookalike fields: %s", b)
	}
}

func TestHostOf(t *testing.T) {
	for in, want := range map[string]string{
		"example.com":            "example.com",
		"example.com/a/b?x=1":    "example.com",
		"example.com:8080/a":     "example.com",
		"example.com?x=1":        "example.com",
		"[2001:db8::1]:8080/x":   "",
		"xn--gmil-63d.com/login": "xn--gmil-63d.com",
	} {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q)=%q want %q", in, got, want)
		}
	}
}

// BenchmarkCheckURLLookalikeOverhead: chi phí thêm của tín hiệu trên đường check URL Bloom-âm.
func BenchmarkCheckURLLookalikeOverhead(b *testing.B) {
	d, err := lookalike.Load("")
	if err != nil {
		b.Fatal(err)
	}

	for _, on := range []bool{false, true} {
		name := "off"
		if on {
			name = "on"
		}

		b.Run(name, func(b *testing.B) {
			ck := newChecker(fakeFilter{false}, newMemCache(), &fakeFinder{})
			if on {
				ck.SetLookalike(d)
			}

			b.ReportAllocs()

			for b.Loop() {
				if _, err := ck.Check(context.Background(), normalize.TypeURL, "https://shop.example.com/a/b?utm_source=x"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
