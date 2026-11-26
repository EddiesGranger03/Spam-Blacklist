package normalize

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
)

type URLParts struct {
	Hostname string
	Port     string
	Path     string
	Query    string
}

// Host trả về host đã chuẩn hóa của URL.
func (p URLParts) Host() string {
	h := p.Hostname
	if strings.Contains(h, ":") {
		h = "[" + h + "]"
	}

	if p.Port != "" {
		return h + ":" + p.Port
	}

	return h
}

// Full trả về dạng đầy đủ host + path + query của URL đã chuẩn hóa.
func (p URLParts) Full() string {
	s := p.Host() + p.Path

	if p.Query != "" {
		s += "?" + p.Query
	}

	return s
}

var trackingParams = map[string]bool{
	"fbclid": true, "gclid": true, "mc_cid": true, "mc_eid": true,
	"igshid": true, "yclid": true, "msclkid": true,
}

// isTracking cho biết tham số query có phải tham số theo dõi (utm_..., fbclid, ...) hay không.
func isTracking(name string) bool {
	name = strings.ToLower(name)
	return strings.HasPrefix(name, "utm_") || trackingParams[name]
}

// ParseURL phân tích và chuẩn hóa một URL (scheme, host, path, query) theo luật blacklist.
func ParseURL(raw string) (URLParts, error) {
	s := stripTabNewline(strings.TrimFunc(raw, isC0OrSpace))
	if s == "" {
		return URLParts{}, invalidf("url is empty")
	}

	if len(s) > MaxURLLength {
		return URLParts{}, invalidf("url is too long")
	}

	s = backslashesToSlashes(s)
	s = schemeSlashes.ReplaceAllString(s, "${1}://")

	if strings.HasPrefix(s, "//") {
		s = "http:" + s
	} else if !hasScheme.MatchString(s) {
		// Chỉ xét scheme ở ĐẦU chuỗi: "luadao.com/x?u=https://a.com" không có scheme (trước đây bị coi là có vì chứa
		// "://" nên trả lỗi "unsupported scheme" thay vì bị chặn).
		s = "http://" + s
	}

	s, err := decodeHostPercent(s)
	if err != nil {
		return URLParts{}, err
	}

	s = escapeStrayPercent(s)

	u, err := url.Parse(s)
	if err != nil {
		return URLParts{}, invalidf("cannot parse url %q: %v", raw, err)
	}

	if sc := strings.ToLower(u.Scheme); sc != "http" && sc != "https" {
		return URLParts{}, invalidf("unsupported scheme %q", u.Scheme)
	}

	host := u.Hostname()
	if !isASCII(host) {
		// Ánh xạ UTS #46 TRƯỚC khi bỏ "www." và dấu chấm cuối: dấu chấm Unicode ("。", "．") và chữ full-width chỉ thành
		// "." và ASCII sau bước này, nên làm sau thì "www。luadao。com" hay "luadao.com。" lách được entry. Host ASCII
		// (mọi giá trị đã lưu) không đi qua nhánh này nên khóa của dữ liệu cũ không đổi.
		mapped, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return URLParts{}, invalidf("invalid host %q: %v", host, err)
		}

		host = mapped
	}

	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if rest, ok := strings.CutPrefix(host, "www."); ok && strings.Contains(rest, ".") {
		host = rest
	}

	if host == "" {
		return URLParts{}, invalidf("url has no host")
	}

	if v4, ok := legacyIPv4(host); ok {
		host = v4
	}

	if ip := net.ParseIP(host); ip != nil {
		// Dạng chuẩn của IP: IPv6 viết gọn và hạ chữ thường, bỏ số 0 thừa; IPv4-mapped IPv6 (::ffff:1.2.3.4) về dạng IPv4.
		// Nhờ vậy các cách viết khác nhau của cùng một địa chỉ cho cùng một khóa tra cứu.
		host = ip.String()
	} else {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return URLParts{}, invalidf("invalid host %q: %v", host, err)
		}

		host = ascii
		if !strings.Contains(host, ".") {
			return URLParts{}, invalidf("host %q has no dot", host)
		}

		if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
			// Nhãn rỗng ("." hay "a..com"): không phải tên miền phân giải được, và "." còn không idempotent (".." -> "." -> lỗi).
			return URLParts{}, invalidf("host %q has an empty label", host)
		}
	}

	port, err := canonicalPort(u.Port())
	if err != nil {
		return URLParts{}, err
	}

	path := canonicalPath(u.EscapedPath())

	q := u.Query()
	for k := range q {
		if isTracking(k) {
			q.Del(k)
		}
	}

	return URLParts{Hostname: host, Port: port, Path: path, Query: q.Encode()}, nil
}

// domainChain trả về host và các domain cha của nó tới eTLD+1 (a.b.com cho a.b.com, b.com), dùng cho khớp kiểu domain.
//
// Số khóa bị chặn trên: host luôn có mặt (entry domain cũ trùng đúng host vẫn khớp), cộng các domain cha có không quá
// MaxDomainDepth nhãn đứng trước eTLD+1. Vì NormalizeEntry từ chối entry domain sâu hơn MaxDomainDepth, mọi entry domain
// hợp lệ là một trong các khóa này, nên giới hạn không làm sót entry nào; nó chỉ ngăn host 120 nhãn sinh 120 khóa.
func domainChain(host string) []string {
	if net.ParseIP(host) != nil {
		return []string{host}
	}

	etld1, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return []string{host}
	}

	chain := []string{host}
	depth := strings.Count(host[:len(host)-len(etld1)], ".") // labels in front of eTLD+1
	cur := host

	for cur != etld1 {
		i := strings.IndexByte(cur, '.')
		if i < 0 {
			break
		}

		cur = cur[i+1:]
		depth--

		if depth <= MaxDomainDepth {
			chain = append(chain, cur)
		}
	}

	return chain
}

// domainDepth trả về số nhãn đứng trước eTLD+1 của host (0 cho "evil.com", 2 cho "a.b.evil.co.uk", 0 cho IP).
func domainDepth(host string) int {
	if net.ParseIP(host) != nil {
		return 0
	}

	etld1, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return 0
	}

	return strings.Count(host[:len(host)-len(etld1)], ".")
}

// appendPathPrefixes thêm vào out các tiền tố "host/seg1/.../segN" của host+path (path đã chuẩn hóa) với N từ 0 tới
// MaxPathDepth, dùng cho khớp kiểu prefix.
//
// Mỗi tiền tố là chuỗi con của cùng một chuỗi host+path (cắt tại từng dấu "/"), nên không tốn cấp phát cho từng tầng:
// chi phí O(len) để tìm dấu "/" cộng O(tổng độ dài) để băm. Vì sao giới hạn MaxPathDepth là an toàn: xem pathDepth.
func appendPathPrefixes(out []string, host, path string) []string {
	s := host + path
	out = append(out, host)

	depth := 0

	for i := len(host) + 1; i < len(s) && depth < MaxPathDepth; i++ {
		if s[i] == '/' {
			out = append(out, s[:i])
			depth++
		}
	}

	if depth < MaxPathDepth && path != "" {
		out = append(out, s)
	}

	return out
}

// pathDepth trả về số segment của path đã chuẩn hóa ("" -> 0, "/a" -> 1, "/a/b" -> 2).
//
// Entry prefix có pathDepth > MaxPathDepth bị NormalizeEntry từ chối. Đây là lý do giới hạn số tầng phía check là an toàn:
// một entry prefix chỉ khớp URL mà path có entry đó làm tiền tố, tức là entry nằm ở tầng <= MaxPathDepth của chính URL đó,
// và appendPathPrefixes luôn sinh đủ các tầng 0..MaxPathDepth dù URL sâu đến đâu. URL sâu hơn vẫn được check bằng
// khóa exact (không giới hạn) và MaxPathDepth tầng đầu, nên không entry hợp lệ nào bị sót.
func pathDepth(path string) int {
	return strings.Count(path, "/")
}

// decodedSlashPath trả về path chuẩn khi coi "%2f" là dấu "/" (nginx, nhiều framework và proxy giải mã %2F trước khi
// định tuyến, nên "/x%2Fy" có thể chính là "/x/y"), và false nếu path không chứa "%2f".
//
// Kết quả đi lại qua canonicalPath nên dot segment lộ ra sau khi giải mã cũng được giải quyết: "/safe%2f..%2fevil"
// thành "/evil", đúng như server giải mã nhìn thấy, chứ không bao giờ thành một tiền tố "/safe" giả.
func decodedSlashPath(path string) (string, bool) {
	if !strings.Contains(path, "%2f") {
		return "", false
	}

	alt := canonicalPath(strings.ReplaceAll(path, "%2f", "/"))

	return alt, alt != path
}

// canonicalPath đưa path của URL về một dạng chuẩn duy nhất, để nhiều cách viết cùng một path không thể
// lọt qua một entry khớp theo path (M9, docs/ATTACK_PUBLIC_API.md). Hàm theo RFC 3986 mục 6.2.2:
//
//  1. các escape % của ký tự không bảo lưu được giải mã (%7e -> ~, %73 -> s), các escape còn lại giữ nguyên;
//  2. dot segment được giải quyết ("/a/./b" và "/a/b/../b" -> "/a/b", không bao giờ vượt gốc), và các dấu / lặp hoặc ở cuối được gộp;
//  3. kết quả được hạ chữ thường (chỉ ASCII: mọi thứ khác đã được percent-encode).
//
// Hạ chữ thường toàn bộ path là lựa chọn có chủ ý cho blacklist: một trang chỉ khác hoa/thường so với trang bị chặn
// nhiều khả năng là cùng một trang (nhiều server và trình chuyển hướng bỏ qua hoa/thường) hơn là một trang vô hại khác,
// trong khi giữ nguyên hoa/thường sẽ cho phép một link lách entry chỉ bằng cách đổi một chữ cái. Dấu / đã escape
// (%2f) KHÔNG được giải mã, vì làm vậy sẽ đổi cấu trúc path. Query được giữ nguyên.
//
// Kết quả luôn bắt đầu bằng "/" trừ khi path rỗng, không có dấu / cuối, và canonicalPath(canonicalPath(p))
// bằng canonicalPath(p): các giá trị lưu trong database là dạng chuẩn và phải giữ như vậy khi chuẩn hóa lại.
func canonicalPath(escaped string) string {
	var b strings.Builder

	b.Grow(len(escaped))

	for i := 0; i < len(escaped); i++ {
		c := escaped[i]

		if c == '%' && i+2 < len(escaped) && isHex(escaped[i+1]) && isHex(escaped[i+2]) {
			v := unhex(escaped[i+1])<<4 | unhex(escaped[i+2])

			if isUnreserved(v) {
				b.WriteByte(v)
			} else {
				b.WriteByte('%')
				b.WriteByte("0123456789ABCDEF"[v>>4])
				b.WriteByte("0123456789ABCDEF"[v&15])
			}

			i += 2

			continue
		}

		b.WriteByte(c)
	}

	var segs []string

	for _, seg := range strings.Split(b.String(), "/") {
		// Tham số path (RFC 3986 "segment;param", ví dụ "/a;jsessionid=XYZ/b"): server bỏ qua nó khi định tuyến, nên
		// "/login;jsessionid=1" là cùng trang với "/login". Bỏ nó đi ngăn một hậu tố ngẫu nhiên làm lách entry.
		if i := strings.IndexByte(seg, ';'); i >= 0 {
			seg = seg[:i]
		}

		switch seg {
		case "", ".":
			// dấu / lặp lại, hoặc một segment không làm gì

		case "..":
			if len(segs) > 0 {
				segs = segs[:len(segs)-1]
			}

		default:
			segs = append(segs, seg)
		}
	}

	if len(segs) == 0 {
		return ""
	}

	return strings.ToLower("/" + strings.Join(segs, "/"))
}

// isHex cho biết byte có phải chữ số hex hay không.
func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// unhex đổi một chữ số hex thành giá trị 0 đến 15.
func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	}

	return c - 'A' + 10
}

// isUnreserved cho biết b có phải ký tự không bảo lưu theo RFC 3986 (ALPHA, DIGIT, "-", ".", "_", "~") hay không.
func isUnreserved(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' ||
		b == '-' || b == '.' || b == '_' || b == '~'
}

// MaxURLLength là độ dài tối đa (byte) của một URL đầu vào, sau khi bỏ khoảng trắng đầu/cuối.
const MaxURLLength = 2048

// MaxPathDepth là số tầng path tối đa của entry prefix, và cũng là số tầng tiền tố tối đa mà Candidates sinh cho một URL.
const MaxPathDepth = 16

// MaxDomainDepth là số nhãn tối đa đứng trước eTLD+1 của entry domain ("a.b.evil.com" có 2), và số domain cha tối đa
// (ngoài chính host) mà Candidates sinh.
const MaxDomainDepth = 10

// isC0OrSpace: WHATWG URL bỏ mọi ký tự điều khiển C0 và dấu cách ở đầu/cuối URL (cộng các khoảng trắng Unicode mà
// strings.TrimSpace vốn đã bỏ trước đây, để không thu hẹp hành vi cũ).
func isC0OrSpace(r rune) bool {
	return r <= 0x20 || r == 0x7f || r == 0x85 || r == 0xa0 || r == 0x1680 || (r >= 0x2000 && r <= 0x200a) ||
		r == 0x2028 || r == 0x2029 || r == 0x202f || r == 0x205f || r == 0x3000
}

// stripTabNewline: WHATWG URL xóa mọi tab, LF và CR ở BẤT KỲ đâu trong URL ("luadao.com/<TAB>x" mở ra luadao.com/x).
// Thiếu bước này net/url báo lỗi ký tự điều khiển và URL độc bị trả về "không hợp lệ" thay vì bị chặn.
func stripTabNewline(s string) string {
	if !strings.ContainsAny(s, "\t\n\r") {
		return s
	}

	return tabNewline.Replace(s)
}

var tabNewline = strings.NewReplacer("\t", "", "\n", "", "\r", "")

// isASCII cho biết s chỉ gồm byte ASCII.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}

	return true
}

// decodeHostPercent giải mã percent-encoding trong tên host của URL tuyệt đối s (đã có "scheme://"), như trình duyệt làm:
// "http://%6cuadao.com/x" mở ra luadao.com. net/url từ chối dạng này, nên thiếu bước này URL bị trả về "không hợp lệ"
// thay vì bị chặn. Byte giải mã ra mà làm đổi cấu trúc URL (/, ?, #, @, :, \, [, ], %, khoảng trắng, ký tự điều khiển)
// bị từ chối, giống trình duyệt. Userinfo, port, IPv6 literal và phần sau host giữ nguyên.
func decodeHostPercent(s string) (string, error) {
	i := strings.Index(s, "://")
	if i < 0 {
		return s, nil
	}

	start := i + 3
	end := len(s)

	if j := strings.IndexAny(s[start:], "/?#"); j >= 0 {
		end = start + j
	}

	if at := strings.LastIndexByte(s[start:end], '@'); at >= 0 {
		start += at + 1
	}

	hostEnd := end
	if j := strings.IndexByte(s[start:end], ':'); j >= 0 {
		hostEnd = start + j
	}

	host := s[start:hostEnd]
	if !strings.Contains(host, "%") || strings.HasPrefix(host, "[") {
		return s, nil
	}

	var b strings.Builder

	b.Grow(len(host))

	for k := 0; k < len(host); k++ {
		c := host[k]
		if c != '%' {
			b.WriteByte(c)
			continue
		}

		if k+2 >= len(host) || !isHex(host[k+1]) || !isHex(host[k+2]) {
			return "", invalidf("invalid percent-encoding in host")
		}

		v := unhex(host[k+1])<<4 | unhex(host[k+2])
		if v <= 0x20 || v == 0x7f || strings.IndexByte(`/?#@:\[]%`, v) >= 0 {
			return "", invalidf("forbidden character in host")
		}

		b.WriteByte(v)
		k += 2
	}

	return s[:start] + b.String() + s[hostEnd:], nil
}

// hasScheme: chuỗi bắt đầu bằng một scheme theo RFC 3986 rồi "://".
var hasScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*://`)

// escapeStrayPercent đổi mọi "%" không đi kèm hai chữ số hex thành "%25". Trình duyệt gửi nguyên "/x%zz" tới server
// (server thấy path đó), còn net/url từ chối nó, nên thiếu bước này URL bị trả về "không hợp lệ" thay vì được check.
// Host đã được decodeHostPercent xử lý (và từ chối "%" lẻ) trước bước này.
func escapeStrayPercent(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}

	var b strings.Builder

	for i := 0; i < len(s); i++ {
		if s[i] == '%' && (i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2])) {
			if b.Len() == 0 {
				b.Grow(len(s) + 8)
				b.WriteString(s[:i])
			}

			b.WriteString("%25")

			continue
		}

		if b.Len() > 0 {
			b.WriteByte(s[i])
		}
	}

	if b.Len() == 0 {
		return s
	}

	return b.String()
}

// canonicalPort đưa port về dạng thập phân không số 0 đầu và bỏ port mặc định: "0443", "443", "80" -> "".
// Trình duyệt coi "luadao.com:0443" là luadao.com:443, nên giữ nguyên chuỗi port sẽ cho một khóa khác và lách được entry.
func canonicalPort(port string) (string, error) {
	if port == "" {
		return "", nil
	}

	n, err := strconv.ParseUint(port, 10, 32)
	if err != nil || n > 65535 {
		return "", invalidf("invalid port %q", port)
	}

	if n == 80 || n == 443 {
		return "", nil
	}

	return strconv.FormatUint(n, 10), nil
}

// schemeSlashes: trình duyệt chấp nhận bất kỳ số dấu / nào sau "http:" ("http:/evil.com", "http:///evil.com").
var schemeSlashes = regexp.MustCompile(`(?i)^(https?):/+`)

// backslashesToSlashes: trình duyệt coi dấu gạch ngược là dấu / trong phần authority và path của URL http(s)
// (http://evil.com\a\b mở ra evil.com/a/b), nên blacklist cũng phải làm vậy. Query và fragment được giữ nguyên.
func backslashesToSlashes(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}

	end := len(s)
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		end = i
	}

	return strings.ReplaceAll(s[:end], "\\", "/") + s[end:]
}

// legacyIPv4 đổi các cách viết IPv4 kiểu inet_aton cũ (trình duyệt vẫn chấp nhận) sang dạng thập phân có dấu chấm:
// "2130706433", "0x7f000001", "0177.0.0.1", "0x7f.1" -> "127.0.0.1". Hàm trả về false với mọi thứ không chỉ gồm
// các số như vậy (để domain bình thường không bao giờ bị động đến), hoặc khi bị tràn.
func legacyIPv4(host string) (string, bool) {
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return "", false
	}

	nums := make([]uint64, len(parts))

	for i, p := range parts {
		n, ok := parseIPv4Part(p)
		if !ok {
			return "", false
		}

		nums[i] = n
	}

	// Mọi phần trừ phần cuối đều là một byte; phần cuối lấp đầy các byte còn lại.
	last := len(nums) - 1
	limit := uint64(1) << (8 * uint(4-last))

	var addr uint64

	for i := 0; i < last; i++ {
		if nums[i] > 255 {
			return "", false
		}

		addr |= nums[i] << (8 * uint(3-i))
	}

	if nums[last] >= limit {
		return "", false
	}

	addr |= nums[last]

	return fmt.Sprintf("%d.%d.%d.%d", addr>>24&255, addr>>16&255, addr>>8&255, addr&255), true
}

// parseIPv4Part đọc một thành phần IPv4 kiểu inet_aton (thập phân, hex hoặc bát phân).
func parseIPv4Part(p string) (uint64, bool) {
	if p == "" || len(p) > 11 {
		return 0, false
	}

	base := 10

	switch {
	case len(p) > 2 && (p[:2] == "0x" || p[:2] == "0X"):
		base, p = 16, p[2:]
	case len(p) > 1 && p[0] == '0':
		base, p = 8, p[1:]
	}

	n, err := strconv.ParseUint(p, base, 64)

	return n, err == nil
}
