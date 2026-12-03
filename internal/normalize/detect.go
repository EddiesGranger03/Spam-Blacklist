package normalize

import (
	"net/netip"
	"strconv"
	"strings"

	"github.com/nyaruka/phonenumbers"
)

// guessSuffixes là các đuôi tên miền được thử khi admin chỉ gõ tên trần, theo thứ tự ưu tiên hiển thị.
var guessSuffixes = [...]string{".com", ".vn", ".com.vn", ".net", ".org", ".net.vn", ".info", ".xyz", ".top", ".shop"}

// DetectType đoán loại (phone hay url) của giá trị admin gõ vào. Chỉ dùng cho trang admin, không dùng trên đường check.
//
// Hàm chỉ nhìn dạng ký tự chứ không thử Phone hay ParseURL: "vinfast.com/0901234567" parse được thành số điện thoại, còn
// "0909.455.856" parse được thành host. Kết quả chỉ là loại, giá trị vẫn có thể bị NormalizeEntry từ chối.
func DetectType(raw string) (Type, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", invalidf("value is empty")
	}

	// Xét IPv4 trước số điện thoại vì "192.168.1.1" cũng chỉ gồm chữ số và dấu chấm.
	if ip, err := netip.ParseAddr(s); err == nil && ip.Is4() {
		return TypeURL, nil
	}

	if looksLikePhone(s) {
		return TypePhone, nil
	}

	if isBareEmail(s) {
		return "", invalidf("email addresses are not supported")
	}

	return TypeURL, nil
}

// looksLikePhone cho biết s chỉ gồm chữ số, dấu cách và + - . ( ), với ít nhất một chữ số.
func looksLikePhone(s string) bool {
	hasDigit := false

	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			hasDigit = true
		case strings.IndexByte(" +-.()", c) >= 0:
		default:
			return false
		}
	}

	return hasDigit
}

// isBareEmail cho biết s có dạng user@host: đúng một "@", không có scheme, path, query hay port. Có một trong các phần đó
// thì "user@" là userinfo của URL.
func isBareEmail(s string) bool {
	user, host, ok := strings.Cut(s, "@")

	return ok && user != "" && host != "" && !strings.Contains(host, "@") && !strings.ContainsAny(s, `/\?:`)
}

// PartialNeedles đổi phần giá trị admin gõ thành chuỗi con cần tìm trong URL và trong số E.164 đã lưu (xem search.Query).
// "0901" thành đầu số "+84901" với region VN; "+84" giữ là đầu số; các chữ số khác tìm ở bất kỳ vị trí nào. phone rỗng nếu raw
// không có dạng số điện thoại.
func PartialNeedles(raw, region string) (url, phone string) {
	url = strings.TrimSpace(raw)
	if looksLikePhone(url) {
		phone = strings.Map(func(r rune) rune {
			if r < '0' || r > '9' {
				return -1
			}

			return r
		}, url)

		if cc := phonenumbers.GetCountryCodeForRegion(region); strings.HasPrefix(url, "+") {
			phone = "+" + phone
		} else if phone[0] == '0' && cc > 0 {
			phone = "+" + strconv.Itoa(cc) + phone[1:]
		}
	}

	// Giá trị đã lưu không có scheme và "www.".
	if _, rest, ok := strings.Cut(url, "://"); ok {
		url = rest
	}

	if len(url) > 4 && strings.EqualFold(url[:4], "www.") {
		url = url[4:]
	}

	return strings.TrimSuffix(url, "/"), phone
}

// GuessDomains trả về các tên miền có thể có của một tên trần ("vinfast" -> "vinfast.com", "vinfast.vn", ...), hoặc nil
// nếu raw không phải đúng một nhãn hostname. Dùng cho gợi ý "có phải bạn muốn tìm" ở trang admin: giá trị lưu trữ được mã
// hóa nên chỉ khớp được chính xác, không tìm theo một phần được.
func GuessDomains(raw string) []string {
	label := strings.ToLower(strings.TrimSpace(raw))
	if !isGuessableLabel(label) {
		return nil
	}

	out := make([]string, 0, len(guessSuffixes))
	for _, suffix := range guessSuffixes {
		out = append(out, label+suffix)
	}

	return out
}

// isGuessableLabel cho biết s là một nhãn hostname dài 2 đến 63 ký tự: a-z, 0-9, dấu "-" ở giữa, có ít nhất một chữ cái.
func isGuessableLabel(s string) bool {
	if len(s) < 2 || len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}

	hasLetter := false

	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= 'a' && c <= 'z':
			hasLetter = true
		case c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}

	return hasLetter
}
