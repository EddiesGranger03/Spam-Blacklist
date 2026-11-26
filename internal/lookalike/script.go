package lookalike

import "unicode"

// scriptSet: các script (UTS #24) xuất hiện trong một label, chỉ những gì cần cho luật mixed-script.
type scriptSet struct {
	latin, cjk bool
	other      *unicode.RangeTable // script "khác" đầu tiên gặp (Cyrillic, Greek, ...)
	mixedOther bool                // gặp từ hai script "khác" trở lên
}

// cjkScripts: các script được phép đi chung với Latin theo mức "Highly Restrictive" của UTS #39 mục 5.2
// (Latin + Han + Hiragana + Katakana; Latin + Han + Bopomofo; Latin + Han + Hangul). Gộp chung cho đơn giản.
var cjkScripts = []*unicode.RangeTable{unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo}

// commonOther: các script hay dùng để giả chữ Latin, thử trước để tránh quét cả unicode.Scripts.
var commonOther = []*unicode.RangeTable{
	unicode.Cyrillic, unicode.Greek, unicode.Armenian, unicode.Cherokee, unicode.Georgian,
	unicode.Arabic, unicode.Hebrew, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Devanagari,
}

// add ghi nhận script của rune r. Common (chữ số, dấu gạch) và Inherited (dấu kết hợp) bị bỏ qua.
func (s *scriptSet) add(r rune) {
	if r < 0x80 {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			s.latin = true
		}

		return
	}

	if unicode.Is(unicode.Latin, r) {
		s.latin = true
		return
	}

	if unicode.Is(unicode.Common, r) || unicode.Is(unicode.Inherited, r) {
		return
	}

	for _, t := range cjkScripts {
		if unicode.Is(t, r) {
			s.cjk = true
			return
		}
	}

	t := scriptOf(r)
	if t == nil {
		return
	}

	if s.other == nil {
		s.other = t
	} else if s.other != t {
		s.mixedOther = true
	}
}

// mixed: label trộn script theo nghĩa "không phải Highly Restrictive": một script khác Latin/CJK đi cùng
// Latin, CJK, hoặc một script khác nữa (vd "pаypal" = Latin + Cyrillic).
func (s *scriptSet) mixed() bool {
	return s.mixedOther || s.other != nil && (s.latin || s.cjk)
}

// scriptOf trả về bảng script chứa r (nil nếu không xác định). Chỉ gọi cho rune ngoài ASCII/Latin/CJK, vốn hiếm.
func scriptOf(r rune) *unicode.RangeTable {
	for _, t := range commonOther {
		if unicode.Is(t, r) {
			return t
		}
	}

	for _, t := range unicode.Scripts {
		if unicode.Is(t, r) {
			return t
		}
	}

	return nil
}
