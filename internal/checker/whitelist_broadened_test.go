package checker

import (
	"context"
	"testing"

	"vsf/internal/model"
	"vsf/internal/normalize"
)

// storeFinder giả lập store.FindMatches: trả về mọi entry có (match_type, value) trùng một khóa ứng viên, giống hệt
// cách store khớp bằng hash + blind (không biết khóa nào là mở rộng).
type storeFinder struct{ entries []model.Entry }

func (f storeFinder) FindMatches(_ context.Context, keys []normalize.Key) ([]model.Entry, error) {
	var out []model.Entry

	for _, e := range f.entries {
		for _, k := range keys {
			if string(k.Type) == e.Type && string(k.MatchType) == e.MatchType && k.Value == e.Value {
				out = append(out, e)
				break
			}
		}
	}

	return out, nil
}

func urlEntry(id int64, mt normalize.MatchType, raw, status string) model.Entry {
	k, err := normalize.NormalizeEntry(normalize.TypeURL, mt, raw, "VN")
	if err != nil {
		panic(err)
	}

	return model.Entry{ID: id, Type: "url", MatchType: string(mt), Value: k.Value, Status: status, Category: "phishing", RiskScore: 50}
}

// Khóa mở rộng (exact bỏ query, host bỏ port, path giải mã %2f) chỉ để khớp BLACKLIST: WHITELIST khớp riêng qua chúng
// không được thắng (open redirect). WHITELIST khớp khóa gốc vẫn thắng BLACKLIST như trước.
func TestWhitelistIgnoresBroadenedKeys(t *testing.T) {
	fd := storeFinder{entries: []model.Entry{
		urlEntry(1, normalize.MatchExact, "site.com/redirect", model.StatusWhitelist),
		urlEntry(2, normalize.MatchDomain, "site.com", model.StatusBlacklist),
		urlEntry(3, normalize.MatchPrefix, "site.com/safe", model.StatusWhitelist),
		urlEntry(4, normalize.MatchExact, "dl.com/uploads/evil.exe", model.StatusBlacklist),
		urlEntry(5, normalize.MatchExact, "site.com/item?id=5", model.StatusWhitelist),
	}}
	c := New("VN", fakeFilter{answer: true}, newMemCache(), fd, fakeEpoch{v: "1"})

	cases := []struct {
		url               string
		blocked, whitened bool
		id                int64
	}{
		{"site.com/redirect?to=evil.com", true, false, 2},         // whitelist chỉ khớp qua exact bỏ query
		{"https://site.com/redirect", false, true, 1},             // khóa gốc: whitelist thắng domain
		{"site.com/redirect?utm_source=x#f", false, true, 1},      // query chỉ có tracking -> vẫn là khóa gốc
		{"http://site.com:8080/redirect", true, false, 2},         // whitelist chỉ khớp qua host bỏ port
		{"site.com/safe/a%2f..%2f..%2fevil", true, false, 2},      // %2f giải mã không bao giờ tạo tiền tố /safe giả
		{"site.com/safe%2fpage", true, false, 2},                  // whitelist prefix chỉ khớp qua path giải mã %2f
		{"site.com/safe/page?x=1", false, true, 3},                // prefix gốc (prefix không xét query) vẫn thắng
		{"site.com/item?id=5", false, true, 5},                    // exact có query, khóa gốc
		{"site.com/item?id=5&x=1", true, false, 2},                // khác query -> không whitelist
		{"dl.com/uploads/evil.exe?download=1", true, false, 4},    // BLACKLIST vẫn dùng khóa mở rộng
		{"http://dl.com:8080/uploads%2Fevil.exe", true, false, 4}, // BLACKLIST qua port + %2f
	}

	for _, tc := range cases {
		res, err := c.Check(context.Background(), normalize.TypeURL, tc.url)
		if err != nil {
			t.Fatalf("%q: %v", tc.url, err)
		}

		if res.Blacklisted != tc.blocked || res.Whitelisted != tc.whitened || res.Match == nil || res.Match.EntryID != tc.id {
			t.Errorf("%q: blacklisted=%v whitelisted=%v match=%+v; want blocked=%v whitelisted=%v id=%d",
				tc.url, res.Blacklisted, res.Whitelisted, res.Match, tc.blocked, tc.whitened, tc.id)
		}
	}
}

func TestDropBroadenedWhitelistKeepsSliceWhenNothingDropped(t *testing.T) {
	_, keys, _ := normalize.Candidates(normalize.TypeURL, "site.com/a", "VN")
	in := []model.Entry{urlEntry(1, normalize.MatchPrefix, "site.com/a", model.StatusWhitelist)}

	if out := dropBroadenedWhitelist(in, keys); len(out) != 1 || &out[0] != &in[0] {
		t.Fatal("không có gì bị bỏ thì phải trả lại đúng slice cũ (không cấp phát)")
	}
}
