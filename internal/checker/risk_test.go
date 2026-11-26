package checker

import (
	"context"
	"sync"
	"testing"

	"vsf/internal/lookalike"
	"vsf/internal/model"
	"vsf/internal/normalize"
	"vsf/internal/urlrisk"
)

type fakeSink struct {
	mu    sync.Mutex
	urls  []string
	level []urlrisk.Level
}

func (s *fakeSink) Offer(u string, a urlrisk.Assessment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.urls = append(s.urls, u)
	s.level = append(s.level, a.Level)
}

func newRisk(t testing.TB) (*lookalike.Detector, *urlrisk.Analyzer) {
	t.Helper()

	d, err := lookalike.Load("")
	if err != nil {
		t.Fatal(err)
	}

	return d, urlrisk.New(d, lookalike.DefaultDomains())
}

const riskyURL = "https://shopee-trungthuong.example/nhanqua"

// The warning is a signal only, and it is given on both safe paths (filter negative and database negative).
func TestRiskWarningNeverBlocks(t *testing.T) {
	d, an := newRisk(t)

	for name, filter := range map[string]bool{"filter negative": false, "database negative": true} {
		sink := &fakeSink{}
		ck := newChecker(fakeFilter{filter}, newMemCache(), &fakeFinder{})
		ck.SetLookalike(d)
		ck.SetRisk(an, sink)

		for range 2 { // the second call is a cache hit when the filter says maybe
			res, err := ck.Check(context.Background(), normalize.TypeURL, riskyURL)
			if err != nil || res.Blacklisted || res.Risk == nil || res.Risk.Level != "dangerous" || len(res.Risk.Reasons) == 0 {
				t.Fatalf("%s: %+v %v", name, res, err)
			}
		}

		if len(sink.urls) != 2 || sink.urls[0] != "shopee-trungthuong.example/nhanqua" || sink.level[0] != urlrisk.Dangerous {
			t.Fatalf("%s: offered %v", name, sink.urls)
		}
	}
}

func TestRiskOnlyForUnlistedURLs(t *testing.T) {
	_, an := newRisk(t)

	for _, status := range []string{model.StatusBlacklist, model.StatusWhitelist} {
		sink := &fakeSink{}
		ck := newChecker(fakeFilter{true}, newMemCache(), &fakeFinder{entries: []model.Entry{{ID: 1, Type: "url",
			MatchType: "domain", Value: "shopee-trungthuong.example", Status: status}}})
		ck.SetRisk(an, sink)

		res, err := ck.Check(context.Background(), normalize.TypeURL, riskyURL)
		if err != nil || res.Risk != nil || len(sink.urls) != 0 || res.Blacklisted == res.Whitelisted {
			t.Fatalf("%s: %+v offered=%v err=%v", status, res, sink.urls, err)
		}
	}

	// Phone numbers are never scored; a nil analyzer switches everything off.
	sink := &fakeSink{}
	ck := newChecker(fakeFilter{false}, newMemCache(), &fakeFinder{})
	ck.SetRisk(an, sink)

	if res, err := ck.Check(context.Background(), normalize.TypePhone, "0901234567"); err != nil || res.Risk != nil || len(sink.urls) != 0 {
		t.Fatalf("phone: %+v %v", res, err)
	}

	ck.SetRisk(nil, nil)

	if res, err := ck.Check(context.Background(), normalize.TypeURL, riskyURL); err != nil || res.Risk != nil {
		t.Fatalf("disabled: %+v %v", res, err)
	}
}

// Without lookalike enabled in the checker the analyzer still finds homoglyphs itself.
func TestRiskWithoutCheckerLookalike(t *testing.T) {
	_, an := newRisk(t)
	ck := newChecker(fakeFilter{false}, newMemCache(), &fakeFinder{})
	ck.SetRisk(an, nil)

	res, err := ck.Check(context.Background(), normalize.TypeURL, "https://gmаil.com/login")
	if err != nil || res.Risk == nil || res.LookalikeOf != "" {
		t.Fatalf("%+v %v", res, err)
	}
}

// BenchmarkCheckURLRiskOverhead: extra cost of the pre-screening on the unlisted URL path (what most checks take).
func BenchmarkCheckURLRiskOverhead(b *testing.B) {
	d, an := newRisk(b)

	for _, c := range []struct{ name, url string }{
		{"clean", "https://shop.example.com/a/b?utm_source=x"},
		{"risky", "https://shopee-trungthuong.example/nhanqua"},
		{"phone", ""},
	} {
		for _, on := range []bool{false, true} {
			name := c.name + "/off"
			if on {
				name = c.name + "/on"
			}

			b.Run(name, func(b *testing.B) {
				ck := newChecker(fakeFilter{false}, newMemCache(), &fakeFinder{})
				ck.SetLookalike(d)

				if on {
					ck.SetRisk(an, discardSink{})
				}

				typ, value := normalize.TypeURL, c.url
				if c.url == "" {
					typ, value = normalize.TypePhone, "0901234567"
				}

				b.ReportAllocs()

				for b.Loop() {
					if _, err := ck.Check(context.Background(), typ, value); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

type discardSink struct{}

func (discardSink) Offer(string, urlrisk.Assessment) {}
