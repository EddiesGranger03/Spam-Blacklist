package lookalike

import (
	"bufio"
	_ "embed"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// confusablesTxt là file dữ liệu Unicode Security Mechanisms (UTS #39) "confusables.txt", phiên bản 18.0.0
// (ngày 2026-08-06), tải nguyên vẹn từ https://www.unicode.org/Public/security/latest/confusables.txt.
// Giấy phép: Unicode License v3 (data/LICENSE-UNICODE.txt), cho phép dùng/phân phối kèm thông báo bản quyền.
// Cập nhật: tải bản mới đè lên data/confusables.txt rồi chạy go test ./internal/lookalike.
//
//go:embed data/confusables.txt
var confusablesTxt string

// maxClosure: số vòng tối đa khi tính bao đóng của bảng map (xem buildTable). Dữ liệu Unicode được thiết kế
// để một lần map là đủ; vòng lặp chỉ để xử lý bước hạ chữ thường thêm vào sau map (vd '0' -> 'O' -> 'o').
const maxClosure = 8

// table là bảng skeleton đã "đóng": rune nguồn -> chuỗi prototype đã hạ chữ thường, đã bỏ dấu kết hợp (Mn),
// và map lại tới điểm bất động. Nhờ vậy lúc tra cứu chỉ cần MỘT lần map cho mỗi rune.
type table struct {
	m     map[rune]string
	ascii [utf8.RuneSelf]string // bảng nhanh cho byte ASCII; "" = giữ nguyên byte
}

// parseConfusables đọc định dạng "SRC ; TARGET... ; MA # chú thích" của confusables.txt.
func parseConfusables(data string) (map[rune]string, error) {
	raw := make(map[rune]string, 7000)
	sc := bufio.NewScanner(strings.NewReader(data))
	line := 0

	for sc.Scan() {
		line++
		s := sc.Text()
		if i := strings.IndexByte(s, '#'); i >= 0 {
			s = s[:i]
		}

		s = strings.TrimSpace(strings.TrimPrefix(s, bom))
		if s == "" {
			continue
		}

		f := strings.Split(s, ";")
		if len(f) < 2 {
			return nil, fmt.Errorf("confusables.txt line %d: want 'src ; target ; type'", line)
		}

		src, err := parseCodepoints(f[0])
		if err != nil || len(src) != 1 {
			return nil, fmt.Errorf("confusables.txt line %d: bad source %q", line, f[0])
		}

		dst, err := parseCodepoints(f[1])
		if err != nil || len(dst) == 0 {
			return nil, fmt.Errorf("confusables.txt line %d: bad target %q", line, f[1])
		}

		raw[src[0]] = string(dst)
	}

	if err := sc.Err(); err != nil {
		return nil, err
	}

	if len(raw) < 1000 {
		return nil, fmt.Errorf("confusables.txt: only %d mappings, file looks truncated", len(raw))
	}

	return raw, nil
}

// parseCodepoints đọc dãy mã hex cách nhau bởi khoảng trắng ("0072 006E").
func parseCodepoints(s string) ([]rune, error) {
	var out []rune

	for _, h := range strings.Fields(s) {
		v, err := strconv.ParseUint(h, 16, 32)
		if err != nil || v > unicode.MaxRune {
			return nil, fmt.Errorf("bad code point %q", h)
		}

		out = append(out, rune(v))
	}

	return out, nil
}

// extraConfusables bổ sung confusables.txt, vốn xếp các chữ này thành nhóm riêng chứ không gộp với chữ Latin: prototype của
// ь, к (và κ), м, т. Mục đã có trong file Unicode thì giữ theo file.
var extraConfusables = map[rune]string{'ƅ': "b", 'ĸ': "k", 'ʍ': "m", 'ᴛ': "t"}

// buildTable tính bao đóng: f(r) = fold(map(NFD(r))) lặp tới điểm bất động, trong đó fold = hạ chữ thường
// + bỏ dấu kết hợp. Độ phức tạp O(N * L * maxClosure) với N ~ 6.7k mục, L độ dài prototype (thường 1-3):
// vài ms, chạy MỘT lần lúc khởi động.
func buildTable(raw map[rune]string) *table {
	t := &table{m: make(map[rune]string, len(raw))}

	for r, v := range raw {
		cur := v

		for range maxClosure {
			next := foldOnce(raw, cur)
			if next == cur {
				break
			}

			cur = next
		}

		if cur != string(r) {
			t.m[r] = cur
		}
	}

	// Chữ hoa ASCII không bao giờ tới đây (host đã hạ chữ thường) nhưng thêm vào để hàm dùng được độc lập.
	for c := rune('A'); c <= 'Z'; c++ {
		if _, ok := t.m[c]; !ok {
			t.m[c] = foldOnce(raw, string(c))
		}
	}

	for c := range rune(utf8.RuneSelf) {
		if v, ok := t.m[c]; ok && v != string(c) {
			t.ascii[c] = v
		}
	}

	return t
}

// foldOnce: một vòng NFD -> map -> hạ chữ thường -> bỏ dấu kết hợp trên chuỗi s.
func foldOnce(raw map[rune]string, s string) string {
	var b strings.Builder

	for _, r := range norm.NFD.String(s) {
		if v, ok := raw[r]; ok {
			for _, x := range norm.NFD.String(v) {
				appendFolded(&b, x)
			}

			continue
		}

		appendFolded(&b, r)
	}

	return b.String()
}

// appendFolded ghi rune đã hạ chữ thường, bỏ qua dấu kết hợp không chiếm chỗ (Mn).
func appendFolded(b *strings.Builder, r rune) {
	if unicode.Is(unicode.Mn, r) {
		return
	}

	b.WriteRune(unicode.ToLower(r))
}

// bom: byte order mark U+FEFF có thể đứng đầu file văn bản UTF-8.
const bom = string(rune(0xFEFF))
