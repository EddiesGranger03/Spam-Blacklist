package main

import (
	"bufio"
	"fmt"
	"strings"

	"golang.org/x/net/publicsuffix"

	"vsf/internal/lookalike"
	"vsf/internal/normalize"
)

// glyphs: ký tự Unicode nhìn giống chữ Latin. Không có kiểu chữ toán học hay full-width (𝐟, ｆ): chuẩn hóa UTS #46 đưa chúng
// về đúng chữ ASCII, tức là domain thật.
var glyphs = map[rune][]rune{
	'a': []rune("аɑα"), 'c': []rune("сϲ"), 'd': []rune("ԁ"), 'e': []rune("е"), 'g': []rune("ɡ"), 'h': []rune("һ"),
	'i': []rune("іı"), 'j': []rune("ј"), 'k': []rune("кκ"), 'l': []rune("ӏ"), 'n': []rune("ո"), 'o': []rune("оοօ"),
	'p': []rune("рρ"), 'q': []rune("ԛ"), 's': []rune("ѕ"), 'u': []rune("սυ"), 'v': []rune("ѵν"), 'w': []rune("ԝ"),
	'b': []rune("ь"), 'm': []rune("м"), 'r': []rune("г"), 't': []rune("т"), 'x': []rune("х"), 'y': []rune("уү"),
}

// asciiGlyphs: kiểu giả mạo chỉ dùng ASCII (faceb00k). Chỉ áp dụng cho nhãn dài, vì nhãn ngắn dễ trùng domain của người khác.
var asciiGlyphs = map[rune][]rune{'o': {'0'}, 'l': {'1'}, 'i': {'1'}}

// minLabel là độ dài tối thiểu của nhãn thương hiệu để sinh biến thể (nhãn ngắn như "x", "vib" dễ trùng domain thật).
const minLabel = 4

// variant là bộ đếm cơ số hỗn hợp sinh lần lượt mọi cách thay ký tự của một nhãn.
type variant struct {
	label, suffix string
	options       [][]rune // ký tự gốc đứng đầu, sau đó là các ký tự thay thế
	digits        []int
}

func newVariant(label, suffix string, table map[rune][]rune) *variant {
	v := &variant{label: label, suffix: suffix}
	for _, r := range label {
		v.options = append(v.options, append([]rune{r}, table[r]...))
	}

	v.digits = make([]int, len(v.options))

	return v
}

// next trả về biến thể kế tiếp (khác nhãn gốc); false khi đã hết.
func (v *variant) next() (string, bool) {
	for i := range v.digits {
		v.digits[i]++
		if v.digits[i] < len(v.options[i]) {
			var b strings.Builder
			for j, d := range v.digits {
				b.WriteRune(v.options[j][d])
			}

			return b.String() + "." + v.suffix, true
		}

		v.digits[i] = 0
	}

	return "", false
}

// writeHomoglyphs ghi tối đa n domain giả mạo (dữ liệu tổng hợp, không phải domain độc đã được xác nhận) của các thương hiệu
// trong danh sách bảo vệ, xoay vòng giữa các thương hiệu. Trả về số dòng đã ghi.
//
// Mọi domain được chuẩn hóa như khi import; loại domain trùng, domain không hợp lệ và domain chuẩn hóa ra chính domain được bảo vệ.
func writeHomoglyphs(w *bufio.Writer, n int) (int, error) {
	det, err := lookalike.New(lookalike.DefaultDomains())
	if err != nil {
		return 0, err
	}

	var active []*variant

	for _, table := range []map[rune][]rune{asciiGlyphs, glyphs} {
		for _, d := range lookalike.DefaultDomains() {
			suffix, _ := publicsuffix.PublicSuffix(d)
			label := strings.TrimSuffix(d, "."+suffix)

			if len(label) < minLabel || strings.Contains(label, ".") || (len(table) == len(asciiGlyphs) && len(label) < 6) {
				continue
			}

			active = append(active, newVariant(label, suffix, table))
		}
	}

	seen := make(map[string]bool, n)
	written := 0

	for len(active) > 0 && written < n {
		kept := active[:0]

		for _, v := range active {
			raw, ok := v.next()
			if !ok {
				continue
			}

			kept = append(kept, v)

			key, err := normalize.NormalizeEntry(normalize.TypeURL, normalize.MatchDomain, raw, "VN")
			if err != nil || seen[key.Value] || det.Protected(key.Value) {
				continue
			}

			seen[key.Value] = true

			if written < n {
				category, risk := "phishing", 90
				if written%5 == 0 {
					category, risk = "malware", 95
				}

				if _, err := fmt.Fprintf(w, "url,%s,domain,%s,%d,gencsv-homoglyph,gia mao %s.%s\n", key.Value, category, risk, v.label, v.suffix); err != nil {
					return written, err
				}

				written++
			}
		}

		active = kept
	}

	return written, nil
}
