package seal

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

const (
	testKey    = "0123456789abcdef0123456789abcdef-data"
	testPepper = "fedcba9876543210fedcba9876543210-pepper"
)

// newTest tạo Sealer với khóa test.
func newTest(t *testing.T) *Sealer {
	t.Helper()

	s, err := New(testKey, testPepper, 1)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// TestSealOpenRoundTrip kiểm tra mã hóa rồi giải mã trả lại đúng bản rõ.
func TestSealOpenRoundTrip(t *testing.T) {
	s := newTest(t)

	blob, err := s.Seal("+84901234567", AADValue)
	if err != nil {
		t.Fatal(err)
	}

	if bytes.Contains(blob, []byte("84901234567")) {
		t.Fatal("ciphertext contains plaintext")
	}

	got, err := s.Open(blob, AADValue)
	if err != nil || got != "+84901234567" {
		t.Fatalf("round trip failed: %q %v", got, err)
	}

	blob2, _ := s.Seal("+84901234567", AADValue)
	if bytes.Equal(blob, blob2) {
		t.Error("nonce reuse: identical ciphertexts for the same plaintext")
	}
}

// TestOpenRejectsTamperingAndWrongColumn kiểm tra giải mã từ chối bản mã bị sửa hoặc sai cột (AAD).
func TestOpenRejectsTamperingAndWrongColumn(t *testing.T) {
	s := newTest(t)
	blob, _ := s.Seal("secret note", AADNote)

	if _, err := s.Open(blob, AADValue); err == nil {
		t.Error("ciphertext moved to another column must not decrypt")
	}

	blob[len(blob)-1] ^= 1
	if _, err := s.Open(blob, AADNote); err == nil {
		t.Error("tampered ciphertext must not decrypt")
	}

	if _, err := s.Open([]byte("short"), AADNote); err == nil {
		t.Error("short input must fail")
	}

	other, _ := New("another-data-key-another-data-key-0000", testPepper, 1)
	good, _ := s.Seal("x", AADNote)

	if _, err := other.Open(good, AADNote); err == nil {
		t.Error("different key must not decrypt")
	}
}

// TestBlind kiểm tra chỉ mục blind ổn định và phụ thuộc vào pepper.
func TestBlind(t *testing.T) {
	s := newTest(t)
	a := s.Blind("phone", "exact", "+84901234567")

	if !bytes.Equal(a, s.Blind("phone", "exact", "+84901234567")) {
		t.Fatal("blind index must be deterministic")
	}

	for _, other := range [][3]string{
		{"phone", "exact", "+84901234568"},
		{"url", "exact", "+84901234567"},
		{"phone", "prefix", "+84901234567"},
	} {
		if bytes.Equal(a, s.Blind(other[0], other[1], other[2])) {
			t.Errorf("collision for %v", other)
		}
	}

	if bytes.Equal(a, s.Blind("phoneexact", "", "+84901234567")) {
		t.Error("field boundary shift must not collide")
	}

	p2, _ := New(testKey, "different-pepper-different-pepper-00", 1)
	if bytes.Equal(a, p2.Blind("phone", "exact", "+84901234567")) {
		t.Error("different pepper must change the index")
	}

	if Hash64(a) == Hash64(s.Blind("phone", "exact", "+84901234568")) {
		t.Error("Hash64 collision on neighbouring numbers")
	}
}

// TestNewValidatesSecrets kiểm tra New từ chối secret quá ngắn hoặc trùng nhau.
func TestNewValidatesSecrets(t *testing.T) {
	if _, err := New("short", testPepper, 1); err == nil {
		t.Error("short key accepted")
	}

	if _, err := New(testKey, "short", 1); err == nil {
		t.Error("short pepper accepted")
	}

	same := strings.Repeat("x", 40)
	if _, err := New(same, same, 1); err == nil {
		t.Error("identical key and pepper accepted")
	}
}

// TestMask kiểm tra hàm che giá trị nhạy cảm.
func TestMask(t *testing.T) {
	cases := map[string]string{
		"+84901234567":           "+84***67",
		"https://evil.example/x": "htt***/x",
		"abc":                    "a***",
		"":                       "",
	}
	for in, want := range cases {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- C4: nhiều khóa theo phiên bản (xoay DATA_KEY) ---

const (
	oldKey  = "old-data-key-old-data-key-old-data-key-0001"
	oldKey2 = "older-data-key-older-data-key-older-key-0002"
)

// newRotated tạo Sealer với khóa hiện tại và các khóa cũ, dùng cho test xoay khóa.
func newRotated(t *testing.T, current string, version int16, retired map[int16]string) *Sealer {
	t.Helper()

	s, err := New(current, testPepper, version, WithRetiredKeys(retired))
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// Dữ liệu mã hóa bằng khóa cũ phải đọc được khi chọn đúng phiên bản, và KHÔNG đọc được khi chọn nhầm phiên bản.
func TestOpenVersionSelectsTheRightKey(t *testing.T) {
	old, err := New(oldKey, testPepper, 1)
	if err != nil {
		t.Fatal(err)
	}

	blobOld, _ := old.Seal("+84901234567", AADValue)

	s := newRotated(t, testKey, 2, map[int16]string{1: oldKey})
	blobNew, _ := s.Seal("+84907654321", AADValue)

	if got, err := s.OpenVersion(1, blobOld, AADValue); err != nil || got != "+84901234567" {
		t.Fatalf("OpenVersion(1) phải đọc được bản mã khóa cũ: %q %v", got, err)
	}

	if got, err := s.OpenVersion(2, blobNew, AADValue); err != nil || got != "+84907654321" {
		t.Fatalf("OpenVersion(2) phải đọc được bản mã khóa hiện tại: %q %v", got, err)
	}

	if _, err := s.OpenVersion(2, blobOld, AADValue); err == nil {
		t.Error("chọn nhầm phiên bản (khóa mới cho bản mã khóa cũ) không được giải mã")
	}

	if _, err := s.OpenVersion(1, blobNew, AADValue); err == nil {
		t.Error("chọn nhầm phiên bản (khóa cũ cho bản mã khóa mới) không được giải mã")
	}

	if s.Version() != 2 {
		t.Errorf("Seal phải dùng khóa hiện tại (phiên bản 2), got %d", s.Version())
	}

	// Open không tham số chỉ dùng khóa hiện tại (cache Redis): bản mã khóa cũ phải bị từ chối.
	if got, err := s.Open(blobNew, AADValue); err != nil || got != "+84907654321" {
		t.Fatalf("Open (khóa hiện tại): %q %v", got, err)
	}

	if _, err := s.Open(blobOld, AADValue); err == nil {
		t.Error("Open không phiên bản không được thử khóa cũ")
	}

	if v := s.Versions(); len(v) != 2 || v[0] != 1 || v[1] != 2 {
		t.Errorf("Versions() = %v, want [1 2]", v)
	}

	if !s.HasVersion(1) || !s.HasVersion(2) || s.HasVersion(3) {
		t.Error("HasVersion sai")
	}
}

// Phiên bản chưa cấu hình phải cho lỗi RÕ RÀNG chỉ ra biến cần đặt, không phải "decryption failed" mơ hồ.
func TestOpenVersionUnknownIsExplicit(t *testing.T) {
	s := newTest(t)

	_, err := s.OpenVersion(7, []byte("x"), AADValue)
	if !errors.Is(err, ErrUnknownKeyVersion) {
		t.Fatalf("want ErrUnknownKeyVersion, got %v", err)
	}

	if !strings.Contains(err.Error(), "DATA_KEY_V7") {
		t.Errorf("thông báo phải nêu biến cần đặt (DATA_KEY_V7): %v", err)
	}
}

// TestNewValidatesRetiredKeys kiểm tra New từ chối khóa cũ không hợp lệ.
func TestNewValidatesRetiredKeys(t *testing.T) {
	cases := map[string]struct {
		cur     string
		version int16
		retired map[int16]string
	}{
		"retired key too short":          {testKey, 2, map[int16]string{1: "short"}},
		"retired key equals current":     {testKey, 2, map[int16]string{1: testKey}},
		"retired key equals pepper":      {testKey, 2, map[int16]string{1: testPepper}},
		"retired version equals current": {testKey, 2, map[int16]string{2: oldKey}},
		"two versions share one secret":  {testKey, 3, map[int16]string{1: oldKey, 2: oldKey}},
		"retired version not positive":   {testKey, 2, map[int16]string{0: oldKey}},
		"current version not positive":   {testKey, 0, nil},
		"current version negative":       {testKey, -1, nil},
	}

	for name, c := range cases {
		if _, err := New(c.cur, testPepper, c.version, WithRetiredKeys(c.retired)); err == nil {
			t.Errorf("%s: phải bị từ chối", name)
		}
	}

	if _, err := New(testKey, testPepper, 3, WithRetiredKeys(map[int16]string{1: oldKey, 2: oldKey2})); err != nil {
		t.Fatalf("cấu hình hợp lệ nhiều khóa cũ phải được chấp nhận: %v", err)
	}
}

// Blind index chỉ phụ thuộc pepper: xoay DATA_KEY không được làm đổi khóa tra cứu.
func TestBlindIndexDoesNotDependOnDataKey(t *testing.T) {
	a := newTest(t)
	b := newRotated(t, oldKey, 2, map[int16]string{1: testKey})

	if !bytes.Equal(a.Blind("phone", "exact", "+84901234567"), b.Blind("phone", "exact", "+84901234567")) {
		t.Fatal("blind index không được đổi khi chỉ xoay DATA_KEY")
	}
}

// Open/OpenVersion với blob rỗng, quá ngắn, đúng bằng nonce+tag, hoặc nil không được panic và phải báo lỗi.
func TestOpenShortAndEmptyBlobs(t *testing.T) {
	s := newTest(t)

	for _, b := range [][]byte{nil, {}, make([]byte, 11), make([]byte, 27), make([]byte, 28), make([]byte, 64)} {
		if _, err := s.Open(b, AADValue); err == nil {
			t.Fatalf("blob %d byte phải bị từ chối", len(b))
		}

		if _, err := s.OpenVersion(1, b, AADValue); err == nil {
			t.Fatalf("OpenVersion blob %d byte phải bị từ chối", len(b))
		}
	}
}

// Seal bản rõ rỗng và bản rõ lớn vẫn round-trip; hai lần Seal cùng bản rõ cho ciphertext khác nhau (nonce ngẫu nhiên).
func TestSealEmptyLargeAndNonceUniqueness(t *testing.T) {
	s := newTest(t)

	for _, pt := range []string{"", strings.Repeat("x", 1<<20), "số-điện-thoại-🔒"} {
		a, err := s.Seal(pt, AADNote)
		if err != nil {
			t.Fatal(err)
		}

		b, _ := s.Seal(pt, AADNote)
		if bytes.Equal(a, b) || bytes.Equal(a[:12], b[:12]) {
			t.Fatal("nonce/ciphertext không được lặp lại")
		}

		got, err := s.Open(a, AADNote)
		if err != nil || got != pt {
			t.Fatalf("round-trip hỏng: %v", err)
		}

		if _, err := s.Open(a, ""); err == nil {
			t.Fatal("AAD rỗng phải không mở được dữ liệu seal với AAD note")
		}
	}
}

// Seal/Open đồng thời an toàn (chạy với -race).
func TestSealConcurrent(t *testing.T) {
	s := newTest(t)
	done := make(chan error, 32)

	for i := 0; i < 32; i++ {
		go func() {
			for j := 0; j < 50; j++ {
				b, err := s.Seal("0901234567", AADValue)
				if err == nil {
					_, err = s.Open(b, AADValue)
				}
				if err != nil {
					done <- err
					return
				}
				_ = s.Blind("phone", "exact", "0901234567")
			}
			done <- nil
		}()
	}

	for i := 0; i < 32; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

// Blind có tiền tố độ dài: dời ranh giới giữa các trường không được cho cùng index.
func TestBlindFieldBoundaries(t *testing.T) {
	s := newTest(t)

	if bytes.Equal(s.Blind("ab", "c", "d"), s.Blind("a", "bc", "d")) {
		t.Fatal("dời ranh giới trường phải cho index khác")
	}

	if bytes.Equal(s.Blind("", "", ""), s.Blind("", "", "\x00")) {
		t.Fatal("chuỗi rỗng và \x00 phải khác nhau")
	}
}

// Hasher khớp Blind + Hash64; FilterDomain ổn định, khác 0, đổi khi đổi pepper, không phụ thuộc DATA_KEY.
func TestHasherAndFilterDomain(t *testing.T) {
	s := newTest(t)

	h, b := s.Hasher()("phone", "exact", "0901234567")
	want := s.Blind("phone", "exact", "0901234567")
	if !bytes.Equal(b, want) || h != Hash64(want) {
		t.Fatal("Hasher phải trả đúng Blind và Hash64")
	}

	d := s.FilterDomain()
	if d == 0 || d != s.FilterDomain() {
		t.Fatal("FilterDomain phải khác 0 và ổn định")
	}

	other, err := New(testKey, testPepper+"-2", 1)
	if err != nil {
		t.Fatal(err)
	}
	if other.FilterDomain() == d {
		t.Fatal("pepper khác phải cho FilterDomain khác")
	}

	sameP, err := New(testKey+"-2", testPepper, 1)
	if err != nil {
		t.Fatal(err)
	}
	if sameP.FilterDomain() != d {
		t.Fatal("FilterDomain không được phụ thuộc DATA_KEY")
	}
}

// Version/Versions/HasVersion phản ánh đúng khóa đã cấu hình; Versions trả bản sao sắp xếp.
func TestVersionsAccessors(t *testing.T) {
	s := newRotated(t, testKey, 3, map[int16]string{1: testKey + "-v1", 2: testKey + "-v2"})

	if s.Version() != 3 || !s.HasVersion(1) || s.HasVersion(4) || s.HasVersion(0) {
		t.Fatal("accessor version sai")
	}

	v := s.Versions()
	if len(v) != 3 || v[0] != 1 || v[2] != 3 {
		t.Fatalf("Versions = %v", v)
	}

	v[0] = 99
	if s.Versions()[0] != 1 {
		t.Fatal("Versions phải trả bản sao")
	}
}

// Biên độ dài secret: đúng 32 ký tự được chấp nhận, 31 bị từ chối; version 0/âm bị từ chối.
func TestNewSecretLengthBoundary(t *testing.T) {
	k32, p32 := strings.Repeat("k", 32), strings.Repeat("p", 32)

	if _, err := New(k32, p32, 1); err != nil {
		t.Fatalf("32 ký tự phải hợp lệ: %v", err)
	}

	for _, c := range []struct {
		k, p string
		v    int16
	}{{k32[:31], p32, 1}, {k32, p32[:31], 1}, {k32, p32, 0}, {k32, p32, -1}, {"", "", 1}} {
		if _, err := New(c.k, c.p, c.v); err == nil {
			t.Fatalf("New(len %d, len %d, %d) phải lỗi", len(c.k), len(c.p), c.v)
		}
	}
}

// Mask với chuỗi đúng 6 và 7 rune (biên), và unicode nhiều byte.
func TestMaskBoundaries(t *testing.T) {
	cases := map[string]string{"123456": "1***", "1234567": "123***67", "ầầầầầầầ": "ầầầ***ầầ", "a": "a***"}
	for in, want := range cases {
		if got := Mask(in); got != want {
			t.Fatalf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
}
