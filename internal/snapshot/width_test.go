package snapshot

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc64"
	"testing"
	"time"

	"vsf/internal/filter"
)

func encodeBits(t *testing.T, k []uint64, bits int) []byte {
	t.Helper()

	f, err := filter.BuildBinaryFuse(k, bits)
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if _, _, err := Encode(&buf, f, PlainDomain, "1", 0); err != nil {
		t.Fatal(err)
	}

	return buf.Bytes()
}

// reseal recomputes the trailing checksum after the test edits a header byte: an intact file of another format.
func reseal(b []byte) []byte {
	binary.LittleEndian.PutUint64(b[len(b)-8:], crc64.Checksum(b[:len(b)-8], crcTable))
	return b
}

const kindOffset = 6 // magic(4) + version(2)

func TestEncodeDecodeBothWidths(t *testing.T) {
	// 100k keys exercise the chunked 16-bit encoding (more than one chunk).
	k := keys(100_000, 5)

	for _, bits := range []int{filter.Width8, filter.Width16} {
		d, err := Decode(bytes.NewReader(encodeBits(t, k, bits)))
		if err != nil {
			t.Fatalf("%d bit: %v", bits, err)
		}

		wantKind := KindBinaryFuse8
		if bits == filter.Width16 {
			wantKind = KindBinaryFuse16
		}

		if d.Kind != wantKind || d.Filter.Bits() != bits || d.Filter.Items != uint64(len(k)) {
			t.Fatalf("%d bit: kind=%d bits=%d items=%d", bits, d.Kind, d.Filter.Bits(), d.Filter.Items)
		}

		for _, h := range k {
			if !d.Filter.Contains(h) {
				t.Fatalf("%d bit: false negative", bits)
			}
		}
	}

	// An empty 16-bit filter keeps its width (otherwise the leader would see a mismatch forever).
	d, err := Decode(bytes.NewReader(encodeBits(t, nil, filter.Width16)))
	if err != nil || d.Filter.Bits() != filter.Width16 {
		t.Fatalf("empty 16-bit: %v %+v", err, d)
	}
}

// An intact snapshot of an unknown kind is unsupported (skip it); damaged bytes that look like one are corrupt.
func TestUnknownKindIsUnsupportedNotCorrupt(t *testing.T) {
	good := encodeBits(t, keys(50_000, 6), filter.Width8)

	future := append([]byte(nil), good...)
	future[kindOffset] = 99

	if _, err := Decode(bytes.NewReader(reseal(future))); !errors.Is(err, ErrUnsupported) || isCorrupt(err) {
		t.Fatalf("intact unknown kind: %v", err)
	}

	damaged := append([]byte(nil), good...)
	damaged[kindOffset] = 99 // checksum not recomputed

	if _, err := Decode(bytes.NewReader(damaged)); !isCorrupt(err) {
		t.Fatalf("damaged kind byte must count as corrupt: %v", err)
	}

	truncated := append([]byte(nil), future[:len(future)-100]...)
	if _, err := Decode(bytes.NewReader(truncated)); !isCorrupt(err) {
		t.Fatalf("truncated: %v", err)
	}
}

func TestSyncerSkipsUnsupportedSnapshotWithoutFlagging(t *testing.T) {
	st := &memStore{}
	free := true
	db := newFakeFeed(1, 2, 3)

	first := NewSyncer(st, db, &fakeLeader{free: &free}, quiet(), Config{PollEvery: time.Millisecond})
	if err := first.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}

	// A "newer release" publishes a snapshot this code does not know.
	st.mu.Lock()
	b := append([]byte(nil), st.snaps[0].data...)
	b[kindOffset] = 99
	meta := st.snaps[0].meta
	meta.ID = 2
	meta.Checksum = 0
	st.snaps = append(st.snaps, memSnap{meta: meta, data: reseal(b)})
	st.mu.Unlock()

	other := &fakeFeed{table: db.table, m: filter.NewManager()}
	busy := false
	pod := NewSyncer(st, other, &fakeLeader{free: &busy}, quiet(), Config{PollEvery: time.Millisecond})

	if err := pod.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}

	if other.Filter().Source().SnapshotID != 1 || other.scans != 0 {
		t.Fatalf("must fall back to the known snapshot: %+v scans=%d", other.Filter().Source(), other.scans)
	}

	st.mu.Lock()
	defer st.mu.Unlock()

	if st.snaps[1].corrupt || pod.Status().CorruptMarked != 0 {
		t.Fatal("an unsupported snapshot was flagged corrupt")
	}
}

// Rolling out FILTER_FP_BITS=16: pods keep serving the 8-bit snapshot, the leader rebuilds once after MinRebuildGap,
// everyone installs the 16-bit one, and it does not keep rebuilding.
func TestLeaderRebuildsWhenWidthDiffers(t *testing.T) {
	st := &memStore{}
	free := true
	db := newFakeFeed(1, 2, 3)
	ctx := context.Background()

	old := NewSyncer(st, db, &fakeLeader{free: &free}, quiet(), Config{PollEvery: time.Millisecond, FingerprintBits: 8})
	if err := old.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}

	old.leader.Release()

	db = &fakeFeed{table: db.table, m: filter.NewManager(), bits: filter.Width16} // the pod restarted with the new flag
	leader := NewSyncer(st, db, &fakeLeader{free: &free}, quiet(),
		Config{PollEvery: time.Millisecond, FingerprintBits: 16, MinRebuildGap: 20 * time.Millisecond})

	if err := leader.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}

	if db.Filter().Current().Static().Bits() != 8 {
		t.Fatal("must start from the stored 8-bit snapshot")
	}

	time.Sleep(30 * time.Millisecond)

	for range 5 {
		leader.Tick(ctx)
		time.Sleep(25 * time.Millisecond)
	}

	if got := db.Filter().Current().Static().Bits(); got != 16 || st.saves != 2 {
		t.Fatalf("width=%d saves=%d, want one rebuild to 16 bit", got, st.saves)
	}

	for _, h := range []uint64{1, 2, 3} {
		if !db.Filter().Test(h) {
			t.Fatalf("false negative %d after the width change", h)
		}
	}
}
