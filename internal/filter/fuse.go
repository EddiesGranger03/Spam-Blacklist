// Package filter implements the in-memory membership filter used by the checker:
// an immutable binary fuse filter built from a snapshot of the blacklist, plus small
// mutable layers for changes made after that snapshot (see Layered).
package filter

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"slices"
)

// BinaryFuse is a static, immutable binary fuse filter
// (Graf & Lemire, "Binary Fuse Filters: Fast and Smaller Than Xor Filters", 2022), with 8- or 16-bit fingerprints:
//
//	 8 bit: about  9 bits per key, false-positive rate about 1/256    (~0.39%)
//	16 bit: about 18 bits per key, false-positive rate about 1/65536  (~0.0015%)
//
// The rate matters per KEY and a URL check tests many keys (domain, path prefixes, ...), so a clean URL reaches the
// database several times as often as a clean phone number with 8 bits. No false negatives with either width.
// Contains is safe for concurrent use; the filter is never mutated after construction.
type BinaryFuse struct {
	Seed               uint64
	SegmentLength      uint32
	SegmentLengthMask  uint32
	SegmentCount       uint32
	SegmentCountLength uint32
	Items              uint64
	Width              uint8    // fingerprint bits: 8 or 16 (0 = 8, the zero value)
	Fingerprints       []uint8  // used when Width is 8
	Wide               []uint16 // used when Width is 16
}

// BinaryFuse8 is the former name of BinaryFuse.
type BinaryFuse8 = BinaryFuse

// Fingerprint widths.
const (
	Width8  = 8
	Width16 = 16
)

// Bits returns the fingerprint width of the filter (8 or 16).
func (f *BinaryFuse) Bits() int {
	if f != nil && f.Width == Width16 {
		return Width16
	}

	return Width8
}

const fuseArity = 3

// ErrFuseConstruction is returned when the peeling never succeeds (practically only with duplicate keys).
var ErrFuseConstruction = errors.New("binary fuse: construction failed")

// murmur64 is the MurmurHash3 finalizer, used to mix key and seed.
func murmur64(h uint64) uint64 {
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

func splitmix64(seed *uint64) uint64 {
	*seed += 0x9e3779b97f4a7c15
	z := *seed
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func fingerprint(hash uint64) uint8 { return uint8(hash ^ (hash >> 32)) } // #nosec G115 -- truncation is the point

func fingerprint16(hash uint64) uint16 { return uint16(hash ^ (hash >> 32)) } // #nosec G115 -- truncation is the point

// positions maps a hash to its three slots; they lie in three consecutive segments, so they are always distinct.
func (f *BinaryFuse) positions(hash uint64) (h0, h1, h2 uint32) {
	hi, _ := bits.Mul64(hash, uint64(f.SegmentCountLength))
	h0 = uint32(hi) // #nosec G115 -- hi < SegmentCountLength (uint32)
	h1 = h0 + f.SegmentLength
	h2 = h1 + f.SegmentLength
	h1 ^= uint32(hash>>18) & f.SegmentLengthMask // #nosec G115 -- masked
	h2 ^= uint32(hash) & f.SegmentLengthMask     // #nosec G115 -- masked
	return
}

func (f *BinaryFuse) init(size uint32) {
	if size < 2 {
		size = 2
	}

	segLen := uint32(1) << int(math.Floor(math.Log(float64(size))/math.Log(3.33)+2.25))
	if segLen > 262144 {
		segLen = 262144
	}

	factor := math.Max(1.125, 0.875+0.25*math.Log(1e6)/math.Log(float64(size)))
	capacity := uint32(math.Round(float64(size) * factor))
	initSegCount := (capacity+segLen-1)/segLen - (fuseArity - 1)
	arrayLen := (initSegCount + fuseArity - 1) * segLen
	segCount := (arrayLen + segLen - 1) / segLen

	if segCount <= fuseArity-1 {
		segCount = 1
	} else {
		segCount -= fuseArity - 1
	}

	f.SegmentLength = segLen
	f.SegmentLengthMask = segLen - 1
	f.SegmentCount = segCount
	f.SegmentCountLength = segCount * segLen
	f.alloc(int((segCount + fuseArity - 1) * segLen))
}

// alloc creates the fingerprint array of the filter's width.
func (f *BinaryFuse) alloc(slots int) {
	if f.Width == Width16 {
		f.Wide = make([]uint16, slots)
	} else {
		f.Fingerprints = make([]uint8, slots)
	}
}

func (f *BinaryFuse) slots() int { return len(f.Fingerprints) + len(f.Wide) }

// Contains reports whether key may be in the set (false means definitely not).
func (f *BinaryFuse) Contains(key uint64) bool {
	if f == nil || f.slots() == 0 {
		return false
	}

	hash := murmur64(key + f.Seed)
	h0, h1, h2 := f.positions(hash)

	if f.Width == Width16 {
		return fingerprint16(hash)^f.Wide[h0]^f.Wide[h1]^f.Wide[h2] == 0
	}

	return fingerprint(hash)^f.Fingerprints[h0]^f.Fingerprints[h1]^f.Fingerprints[h2] == 0
}

// SizeBytes is the memory held by the fingerprint array.
func (f *BinaryFuse) SizeBytes() uint64 {
	if f == nil {
		return 0
	}

	return uint64(len(f.Fingerprints)) + 2*uint64(len(f.Wide))
}

// DedupeSorted sorts keys in place and removes duplicates, returning the shortened slice.
// O(n log n), no extra memory. Binary fuse construction requires unique keys.
func DedupeSorted(keys []uint64) []uint64 {
	slices.Sort(keys)
	return slices.Compact(keys)
}

// BuildBinaryFuse8 builds an 8-bit filter (see BuildBinaryFuse).
func BuildBinaryFuse8(keys []uint64) (*BinaryFuse, error) { return BuildBinaryFuse(keys, Width8) }

// BuildBinaryFuse builds a filter with bits-wide fingerprints (8 or 16) from UNIQUE keys (call DedupeSorted first;
// duplicates make construction fail). keys is not modified. Construction is O(n) expected time; transient memory is
// about 15 bytes per key on top of keys (counts, xor-hashes, queue and the peel stack).
func BuildBinaryFuse(keys []uint64, bits int) (*BinaryFuse, error) {
	if bits != Width8 && bits != Width16 {
		return nil, fmt.Errorf("binary fuse: fingerprint width must be %d or %d, got %d", Width8, Width16, bits)
	}

	if len(keys) > math.MaxUint32/2 {
		return nil, fmt.Errorf("binary fuse: too many keys (%d)", len(keys))
	}

	f := &BinaryFuse{Items: uint64(len(keys)), Width: uint8(bits)} // #nosec G115 -- 8 or 16
	if len(keys) == 0 {
		return f, nil
	}

	size := uint32(len(keys)) // #nosec G115 -- bounded above
	f.init(size)

	arrayLen := uint32(f.slots()) // #nosec G115 -- (segCount+2)*segLen fits uint32
	counts := make([]uint8, arrayLen)
	xors := make([]uint64, arrayLen)
	queue := make([]uint32, 0, 1024)
	stackHash := make([]uint64, 0, size)
	stackIdx := make([]uint32, 0, size)

	rng := uint64(0x726b2b9d438b9d4d)

	for attempt := 0; attempt < 100; attempt++ {
		f.Seed = splitmix64(&rng)
		clear(counts)
		clear(xors)
		stackHash, stackIdx, queue = stackHash[:0], stackIdx[:0], queue[:0]
		overflow := false

		for _, k := range keys {
			hash := murmur64(k + f.Seed)
			h0, h1, h2 := f.positions(hash)

			for _, p := range [3]uint32{h0, h1, h2} {
				if counts[p] == math.MaxUint8 {
					overflow = true
				}
				counts[p]++
				xors[p] ^= hash
			}
		}

		if overflow {
			continue
		}

		for i, c := range counts {
			if c == 1 {
				queue = append(queue, uint32(i)) // #nosec G115 -- i < arrayLen
			}
		}

		for len(queue) > 0 {
			idx := queue[len(queue)-1]
			queue = queue[:len(queue)-1]

			if counts[idx] != 1 {
				continue
			}

			hash := xors[idx]
			stackHash = append(stackHash, hash)
			stackIdx = append(stackIdx, idx)

			h0, h1, h2 := f.positions(hash)
			for _, p := range [3]uint32{h0, h1, h2} {
				counts[p]--
				xors[p] ^= hash

				if p != idx && counts[p] == 1 {
					queue = append(queue, p)
				}
			}
		}

		if uint32(len(stackHash)) == size { // #nosec G115 -- bounded
			break
		}
	}

	if uint32(len(stackHash)) != size { // #nosec G115 -- bounded
		return nil, ErrFuseConstruction
	}

	for i := len(stackHash) - 1; i >= 0; i-- {
		hash, idx := stackHash[i], stackIdx[i]
		h0, h1, h2 := f.positions(hash)
		// idx's own (still zero) slot contributes nothing to v, so this makes the xor of all three equal the fingerprint.
		if f.Width == Width16 {
			f.Wide[idx] = fingerprint16(hash) ^ f.Wide[h0] ^ f.Wide[h1] ^ f.Wide[h2]
		} else {
			f.Fingerprints[idx] = fingerprint(hash) ^ f.Fingerprints[h0] ^ f.Fingerprints[h1] ^ f.Fingerprints[h2]
		}
	}

	return f, nil
}

const fuseHeaderLen = 8 + 4*4 + 8 + 8

// wideChunk: 16-bit fingerprints are encoded through a small buffer instead of one allocation of the whole array.
const wideChunk = 32 << 10 // fingerprints

// WriteTo serialises the filter (little-endian header followed by the fingerprints). The width is not part of the
// payload: the snapshot header records it.
func (f *BinaryFuse) WriteTo(w io.Writer) (int64, error) {
	var hdr [fuseHeaderLen]byte
	binary.LittleEndian.PutUint64(hdr[0:], f.Seed)
	binary.LittleEndian.PutUint32(hdr[8:], f.SegmentLength)
	binary.LittleEndian.PutUint32(hdr[12:], f.SegmentLengthMask)
	binary.LittleEndian.PutUint32(hdr[16:], f.SegmentCount)
	binary.LittleEndian.PutUint32(hdr[20:], f.SegmentCountLength)
	binary.LittleEndian.PutUint64(hdr[24:], f.Items)
	binary.LittleEndian.PutUint64(hdr[32:], uint64(f.slots())) // #nosec G115 -- a slice length is not negative

	n, err := w.Write(hdr[:])
	total := int64(n)
	if err != nil {
		return total, err
	}

	if f.Width != Width16 {
		m, err := w.Write(f.Fingerprints)
		return total + int64(m), err
	}

	buf := make([]byte, 0, 2*wideChunk)

	for i := 0; i < len(f.Wide); i += wideChunk {
		buf = buf[:0]
		for _, v := range f.Wide[i:min(i+wideChunk, len(f.Wide))] {
			buf = binary.LittleEndian.AppendUint16(buf, v)
		}

		m, err := w.Write(buf)
		total += int64(m)
		if err != nil {
			return total, err
		}
	}

	return total, nil
}

// ReadBinaryFuse8 reads an 8-bit filter (see ReadBinaryFuse).
func ReadBinaryFuse8(r io.Reader, maxBytes uint64) (*BinaryFuse, error) {
	return ReadBinaryFuse(r, maxBytes, Width8)
}

// ReadBinaryFuse is the inverse of WriteTo for a filter of the given width; it validates the geometry so a corrupt
// input cannot cause out-of-range reads in Contains.
func ReadBinaryFuse(r io.Reader, maxBytes uint64, bits int) (*BinaryFuse, error) {
	if bits != Width8 && bits != Width16 {
		return nil, fmt.Errorf("binary fuse: fingerprint width must be %d or %d, got %d", Width8, Width16, bits)
	}

	var hdr [fuseHeaderLen]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}

	f := &BinaryFuse{
		Seed:               binary.LittleEndian.Uint64(hdr[0:]),
		SegmentLength:      binary.LittleEndian.Uint32(hdr[8:]),
		SegmentLengthMask:  binary.LittleEndian.Uint32(hdr[12:]),
		SegmentCount:       binary.LittleEndian.Uint32(hdr[16:]),
		SegmentCountLength: binary.LittleEndian.Uint32(hdr[20:]),
		Items:              binary.LittleEndian.Uint64(hdr[24:]),
		Width:              uint8(bits), // #nosec G115 -- 8 or 16
	}
	n := binary.LittleEndian.Uint64(hdr[32:])

	if n > maxBytes/(uint64(bits)/8) { // #nosec G115 -- 8 or 16
		return nil, fmt.Errorf("binary fuse: fingerprint array of %d slots exceeds the %d byte limit", n, maxBytes)
	}

	if n > 0 {
		sl := uint64(f.SegmentLength)
		if sl == 0 || sl&(sl-1) != 0 || f.SegmentLengthMask != f.SegmentLength-1 ||
			uint64(f.SegmentCountLength) != uint64(f.SegmentCount)*sl ||
			n != (uint64(f.SegmentCount)+fuseArity-1)*sl {
			return nil, errors.New("binary fuse: inconsistent geometry")
		}
	}

	f.alloc(int(n)) // #nosec G115 -- bounded by maxBytes

	if bits == Width8 {
		if _, err := io.ReadFull(r, f.Fingerprints); err != nil {
			return nil, err
		}

		return f, nil
	}

	buf := make([]byte, 2*wideChunk)

	for i := 0; i < len(f.Wide); i += wideChunk {
		part := f.Wide[i:min(i+wideChunk, len(f.Wide))]
		if _, err := io.ReadFull(r, buf[:2*len(part)]); err != nil {
			return nil, err
		}

		for j := range part {
			part[j] = binary.LittleEndian.Uint16(buf[2*j:])
		}
	}

	return f, nil
}
