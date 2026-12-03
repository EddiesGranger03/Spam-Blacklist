package normalize

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestDetectType(t *testing.T) {
	cases := []struct {
		in   string
		want Type // rỗng nghĩa là phải trả lỗi bọc ErrInvalid
	}{
		{"", ""},
		{" \t\r\n ", ""},

		{"0952521522", TypePhone},
		{"+84 952 521 522", TypePhone},
		{"  (+84) 952-521-522  ", TypePhone},
		{"0909.455.856", TypePhone},
		{"1900 1234", TypePhone},
		{"113", TypePhone},
		{"256.1.1.1", TypePhone}, // không phải IPv4 hợp lệ
		{"1.2.3", TypePhone},
		{"192.168.001.001", TypePhone}, // số 0 thừa: không phải IPv4 chặt

		{"192.168.1.1", TypeURL},
		{" 1.1.1.1 ", TypeURL},
		{"1.1.1.1:8080/x", TypeURL},
		{"::1", TypeURL},
		{"vinfast", TypeURL},
		{"vinfast.com", TypeURL},
		{"vinfast.com/0901234567", TypeURL},
		{"0901234567.com", TypeURL},
		{"https://vinfast.com/a?b=1", TypeURL},
		{"+-.()", TypeURL},      // không có chữ số nào
		{"٠٩٠١٢٣٤٥٦٧", TypeURL}, // chỉ chữ số ASCII mới tính là số điện thoại

		{"user@luadao.com", ""},
		{"  User.Name+tag@luadao.com ", ""},
		{"0901234567@luadao.com", ""},
		{"user@luadao.com/x", TypeURL},
		{"user@luadao.com?x=1", TypeURL},
		{"user@luadao.com:8080", TypeURL},
		{"http://user@host", TypeURL},
		{"a@b@luadao.com", TypeURL},
		{"@luadao.com", TypeURL},
	}

	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got, err := DetectType(c.in)
			if got != c.want {
				t.Errorf("DetectType(%q) = %q, want %q", c.in, got, c.want)
			}

			if c.want == "" && !errors.Is(err, ErrInvalid) {
				t.Errorf("DetectType(%q) error = %v, want ErrInvalid", c.in, err)
			}

			if c.want != "" && err != nil {
				t.Errorf("DetectType(%q) unexpected error: %v", c.in, err)
			}
		})
	}
}

func TestGuessDomains(t *testing.T) {
	suffixes := []string{".com", ".vn", ".com.vn", ".net", ".org", ".net.vn", ".info", ".xyz", ".top", ".shop"}
	long := strings.Repeat("a", 63)

	cases := []struct {
		in    string
		label string // rỗng nghĩa là phải trả nil
	}{
		{"vinfast", "vinfast"},
		{"  VinFast ", "vinfast"},
		{"vin-fast", "vin-fast"},
		{"24h", "24h"},
		{"ab", "ab"},
		{long, long},

		{"", ""},
		{" \t ", ""},
		{"a", ""},
		{long + "a", ""},
		{"113", ""},
		{"1-2", ""},
		{"-vinfast", ""},
		{"vinfast-", ""},
		{"vinfast.com", ""},
		{"vinfast/x", ""},
		{"vin fast", ""},
		{"vin_fast", ""},
		{"lừađảo", ""},
		{"user@host", ""},
	}

	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			var want []string

			if c.label != "" {
				for _, s := range suffixes {
					want = append(want, c.label+s)
				}
			}

			got := GuessDomains(c.in)
			if !slices.Equal(got, want) || (want == nil && got != nil) {
				t.Errorf("GuessDomains(%q) = %v, want %v", c.in, got, want)
			}
		})
	}
}

func TestPartialNeedles(t *testing.T) {
	for _, tc := range []struct{ raw, url, phone string }{
		{" vinfast ", "vinfast", ""},
		{"https://www.evil.com/", "evil.com", ""},
		{"0901", "0901", "+84901"},
		{"0901 234", "0901 234", "+84901234"},
		{"+84 90", "+84 90", "+8490"},
		{"234567", "234567", "234567"},
		{"192.168", "192.168", "192168"},
		{"", "", ""},
	} {
		if u, p := PartialNeedles(tc.raw, "VN"); u != tc.url || p != tc.phone {
			t.Errorf("%q: got %q %q, want %q %q", tc.raw, u, p, tc.url, tc.phone)
		}
	}
}
