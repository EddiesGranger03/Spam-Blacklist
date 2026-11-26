package main

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

func TestParseShapes(t *testing.T) {
	if _, err := parseShapes(defaultShapes); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"", "foo=1", "short=x", "short=0", "short"} {
		if _, err := parseShapes(bad); err == nil {
			t.Errorf("parseShapes(%q) phải lỗi", bad)
		}
	}
}

func TestMissURLShapes(t *testing.T) {
	rng := rand.New(rand.NewSource(1)) // #nosec G404 -- test
	for _, shape := range []string{"short", "sub", "deep", "long", "homoglyph", "query"} {
		u := missURL(rng, shape)
		if !strings.HasPrefix(u, "https://") || len(u) > 2048 {
			t.Errorf("%s: URL không hợp lệ (len=%d): %.60s", shape, len(u), u)
		}
	}

	if n := strings.Count(missURL(rng, "deep"), "/"); n < 14 {
		t.Errorf("deep chỉ có %d dấu /", n)
	}

	if n := len(missURL(rng, "long")); n < 1700 {
		t.Errorf("long chỉ dài %d", n)
	}
}

func TestHitURLMatchesEntry(t *testing.T) {
	rng := rand.New(rand.NewSource(2)) // #nosec G404 -- test
	if u := hitURL(rng, urlEntry{"domain", "bad1.xyz"}); !strings.Contains(u, "bad1.xyz") {
		t.Error(u)
	}

	if u := hitURL(rng, urlEntry{"prefix", "p1.com/a/b"}); !strings.HasPrefix(u, "https://p1.com/a/b") {
		t.Error(u)
	}

	if u := hitURL(rng, urlEntry{"exact", "e1.net/x?id=1"}); u != "https://e1.net/x?id=1" {
		t.Error(u)
	}
}

func TestPrintWindows(t *testing.T) {
	var b strings.Builder

	ss := []sample{{0, time.Millisecond, 200}, {time.Second, 2 * time.Millisecond, 429}, {11 * time.Second, time.Millisecond, 200}}
	printWindows(&b, ss, 10*time.Second)

	if got := strings.Count(b.String(), "window "); got != 2 || !strings.Contains(b.String(), "non200=1") {
		t.Errorf("sai cửa sổ: %q", b.String())
	}
}
