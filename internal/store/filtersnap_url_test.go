package store

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"vsf/internal/cache"
	"vsf/internal/changefeed"
	"vsf/internal/checker"
	"vsf/internal/filter"
	"vsf/internal/model"
	"vsf/internal/normalize"
	"vsf/internal/snapshot"
)

// URL entries through the filter: the leader builds a snapshot, a second pod starts from it without scanning, then
// entries are added, re-statused, re-valued and deleted, and a restarted pod replays them. Both fingerprint widths.
func TestURLEntriesThroughSnapshot(t *testing.T) {
	for _, bits := range []int{filter.Width8, filter.Width16} {
		t.Run(fmt.Sprintf("fp%d", bits), func(t *testing.T) { urlThroughSnapshot(t, bits) })
	}
}

func urlThroughSnapshot(t *testing.T, bits int) {
	s := newTestStore(t)
	ensureStatusColumn(t, s)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	add := func(mt normalize.MatchType, v, status string) int64 {
		k := mustKey(t, normalize.TypeURL, mt, v)
		e, err := s.CreateEntry(ctx, k, model.EntryInput{Category: "scam", Status: status}, actor)
		if err != nil {
			t.Fatalf("create %s: %v", v, err)
		}

		return e.ID
	}

	dom := add(normalize.MatchDomain, "dom-x.com", "")
	pre := add(normalize.MatchPrefix, "pre-x.com/uploads/evil", "")
	exa := add(normalize.MatchExact, "ex-x.com/file.exe", "")
	add(normalize.MatchExact, "q-x.com/item?id=5", "")
	add(normalize.MatchPrefix, "port-x.com:8443/a", "")
	add(normalize.MatchPrefix, "enc-x.com/safe/evil", "")
	add(normalize.MatchDomain, "bücher-x.de", "")
	add(normalize.MatchDomain, "192.0.2.77", "")
	phone := mustKey(t, normalize.TypePhone, "", "0988111222")
	if _, err := s.CreateEntry(ctx, phone, model.EntryInput{Category: "spam"}, actor); err != nil {
		t.Fatal(err)
	}

	pod := func(src *countingSource) (*changefeed.Feed, *checker.Checker) {
		feed := changefeed.New(src, filter.NewManager(), log)
		feed.SetFingerprintBits(bits)
		leader := s.Leader(SnapshotLeaderLockID)
		t.Cleanup(leader.Release)

		sy := snapshot.NewSyncer(s.Snapshots(), feed, leader, log, snapshot.Config{PollEvery: 20 * time.Millisecond})
		bctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		if err := sy.Bootstrap(bctx); err != nil {
			t.Fatal(err)
		}

		return feed, checker.New("VN", feed.Filter(), cache.Noop{}, s, feed)
	}

	expect := func(name string, c *checker.Checker, typ normalize.Type, raw string, black, white bool) {
		res, err := c.Check(ctx, typ, raw)
		if err != nil {
			t.Fatalf("%s %s: %v", name, raw, err)
		}

		if res.Blacklisted != black || res.Whitelisted != white {
			t.Errorf("%s: %-52s blacklisted=%v whitelisted=%v, want %v/%v", name, raw, res.Blacklisted, res.Whitelisted, black, white)
		}
	}

	_, a := pod(&countingSource{Store: s}) // leader: scans and publishes
	srcB := &countingSource{Store: s}
	feedB, b := pod(srcB)

	if srcB.scans != 0 || feedB.Filter().Source().SnapshotID == 0 || feedB.Filter().Current().Static().Bits() != bits {
		t.Fatalf("pod B must start from the %d-bit snapshot (scans=%d)", bits, srcB.scans)
	}

	deep := "https://dom-x.com/" + strings.Repeat("d/", 40) + "z"
	blocked := []string{
		"dom-x.com", "https://WWW.DOM-X.COM./any?x=1", "http://a.b.dom-x.com:8080/p", deep,
		"pre-x.com/uploads/evil", "https://pre-x.com/uploads/EVIL/a.exe?d=1", "pre-x.com:9999/uploads/evil/x",
		"ex-x.com/file.exe", "ex-x.com/file.exe?download=1",
		"https://q-x.com/item?id=5&utm_source=zz", "port-x.com:8443/a/b",
		"enc-x.com/safe%2Fevil", "enc-x.com/other/..%2Fsafe/evil", "http://bücher-x.de/x", "http://xn--bcher-x-n2a.de/",
		"http://192.0.2.77/login", "http://3221226061/",
	}
	clean := []string{
		"notdom-x.com", "dom-x.com.vn", "pre-x.com/uploads/evilx", "pre-x.com/uploads", "ex-x.com/file.exe/child",
		"q-x.com/item?id=6", "q-x.com/item", "port-x.com/a", "clean-x.org/uploads/evil",
	}

	for name, c := range map[string]*checker.Checker{"leader": a, "from-snapshot": b} {
		for _, u := range blocked {
			expect(name, c, normalize.TypeURL, u, true, false)
		}

		for _, u := range clean {
			expect(name, c, normalize.TypeURL, u, false, false)
		}

		expect(name, c, normalize.TypePhone, "0988111222", true, false)
	}

	// Changes AFTER the snapshot: delta and removed layers.
	add(normalize.MatchDomain, "new-x.com", "")
	add(normalize.MatchExact, "dom-x.com/ok", model.StatusWhitelist) // whitelist under a blocked domain
	if _, err := s.UpdateEntry(ctx, dom, model.EntryInput{Category: "scam", Status: model.StatusBlacklist, RiskScore: 70}, actor); err != nil {
		t.Fatal(err)
	}

	if _, err := s.UpdateEntry(ctx, pre, model.EntryInput{Category: "scam", Status: model.StatusWhitelist}, actor); err != nil {
		t.Fatal(err)
	}

	newKey := mustKey(t, normalize.TypeURL, normalize.MatchExact, "ex-x.com/moved.exe")
	if _, err := s.UpdateEntryKey(ctx, exa, model.EntryInput{Category: "scam"}, &newKey, actor); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteEntry(ctx, func() int64 { return add(normalize.MatchDomain, "gone-x.com", "") }(), actor); err != nil {
		t.Fatal(err)
	}

	after := func(name string, c *checker.Checker) {
		expect(name, c, normalize.TypeURL, "https://sub.new-x.com/q", true, false)
		expect(name, c, normalize.TypeURL, "dom-x.com/ok", false, true)
		expect(name, c, normalize.TypeURL, "dom-x.com/ok?next=evil", true, false)
		expect(name, c, normalize.TypeURL, "dom-x.com/other", true, false)
		expect(name, c, normalize.TypeURL, "pre-x.com/uploads/evil/a.exe", false, false) // whitelisted hash left the filter
		expect(name, c, normalize.TypeURL, "ex-x.com/file.exe", false, false)
		expect(name, c, normalize.TypeURL, "ex-x.com/moved.exe?x=1", true, false)
		expect(name, c, normalize.TypeURL, "gone-x.com/p", false, false)
	}

	if err := feedB.SyncNow(ctx); err != nil {
		t.Fatal(err)
	}

	after("from-snapshot+sync", b)

	srcC := &countingSource{Store: s}
	feedC, c := pod(srcC) // restart: old snapshot + change_log replay

	if err := feedC.SyncNow(ctx); err != nil {
		t.Fatal(err)
	}

	after("restart-replay", c)

	if srcC.scans != 0 {
		t.Errorf("restarted pod scanned the table %d times", srcC.scans)
	}
}
