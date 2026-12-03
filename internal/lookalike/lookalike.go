// Package lookalike phát hiện domain "nhìn giống" một domain được bảo vệ (homograph / IDN spoofing), ví dụ
// "gmаil.com" với chữ "а" Cyrillic, "g00gle.com", "rnomo.vn" (rn ~ m), "login-gmаil.com" hay
// "gmail.com.evil.net".
//
// Thuật toán tất định, không dùng AI: skeleton theo Unicode UTS #39 mục 4 (confusables.txt), so khớp O(1)
// bằng map skeleton -> domain dựng một lần lúc khởi động. Package chỉ trả TÍN HIỆU (Finding), không chặn:
// quyết định blacklist/whitelist vẫn do checker quyết định, còn hiển thị cảnh báo là việc của frontend.
package lookalike

import (
	"bufio"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
	"golang.org/x/text/unicode/norm"
)

// Reason: vì sao một host bị coi là nhìn giống domain được bảo vệ. Giá trị là chuỗi ổn định, trả ra API.
type Reason string

const (
	// ReasonConfusable: domain đăng ký (hoặc label thương hiệu của nó) có cùng skeleton với một domain được
	// bảo vệ nhưng không phải domain đó: gmаil.com, g00gle.com, rnomo.vn, xn--80ak6aa92e.com, gmаil.net.
	ReasonConfusable Reason = "confusable"
	// ReasonCombo: một phần (tách theo "-") của label thương hiệu là bản giả của thương hiệu được bảo vệ:
	// login-gmаil.com, vietcombank-xacthuc.com KHÔNG bị (chữ thật), nhưng vietc0mbank-xacthuc.com thì bị.
	ReasonCombo Reason = "combo"
	// ReasonSubdomain: domain được bảo vệ (hoặc bản giả label của nó) nằm ở phần subdomain của một domain
	// khác: gmail.com.evil.net, gmаil.evil.net.
	ReasonSubdomain Reason = "subdomain"
	// ReasonMixedScript: một label trộn script đáng ngờ (vd Latin + Cyrillic) nhưng không khớp domain bảo vệ nào.
	ReasonMixedScript Reason = "mixed_script"
)

// Finding là kết quả của CheckHost. Rỗng (Reason == "") nghĩa là không có gì đáng ngờ.
type Finding struct {
	// Of: domain được bảo vệ mà host nhìn giống (rỗng với ReasonMixedScript).
	Of     string
	Reason Reason
}

// Found cho biết có tín hiệu hay không.
func (f Finding) Found() bool { return f.Reason != "" }

// Giới hạn giữ chi phí mỗi lần kiểm tra cố định và không cấp phát.
const (
	maxLabels = 16 // chỉ xét 16 label bên phải; host thật hiếm khi dài hơn
	maxWindow = 4  // domain bảo vệ dài nhất cỡ "a.b.com.vn"
	// minLabelLen: label thương hiệu ngắn hơn không dùng cho luật khớp label (khác TLD, combo, subdomain),
	// vì quá dễ trùng ngẫu nhiên ("vib", "acb", "be", "x"). Vẫn được bảo vệ ở mức cả domain (acb.com.vn).
	minLabelLen = 4
	// minASCIILabelLen: label thuần ASCII (không có chữ ngoại lai) chỉ khớp label khi thương hiệu dài từ 5:
	// sai khác kiểu 0/o, 1/l, rn/m ở tên ngắn dễ trùng domain hợp lệ hơn.
	minASCIILabelLen = 5
	maxFileBytes     = 1 << 20
)

type protected struct {
	domain string // domain đăng ký dạng ASCII (punycode), vd "vietcombank.com.vn"
	brand  string // label thương hiệu dạng Unicode đã giải mã, vd "vietcombank"
}

// Detector giữ các bảng tra cứu dựng một lần. An toàn khi dùng đồng thời (chỉ đọc sau New).
type Detector struct {
	t       *table
	list    []protected
	exact   map[string]struct{} // domain đăng ký ASCII của các domain bảo vệ: không bao giờ gắn cờ
	bySkel  map[string]int32    // skeleton(domain đăng ký) -> chỉ số trong list; ^chỉ số (âm) = biến thể, xem addOneForI
	byLabel map[string]int32    // như bySkel cho skeleton(label thương hiệu), chỉ thương hiệu dài >= minLabelLen
}

//go:embed data/protected.txt
var defaultProtected string

var sharedTable = sync.OnceValues(func() (*table, error) {
	raw, err := parseConfusables(confusablesTxt)
	if err != nil {
		return nil, err
	}

	for r, v := range extraConfusables {
		if _, ok := raw[r]; !ok {
			raw[r] = v
		}
	}

	return buildTable(raw), nil
})

// DefaultDomains trả về danh sách domain bảo vệ nhúng sẵn (data/protected.txt), đã bỏ chú thích.
func DefaultDomains() []string { return parseList(defaultProtected) }

// Load tạo Detector từ danh sách mặc định cộng thêm các domain trong file path (nếu path khác rỗng).
// Định dạng file: một domain mỗi dòng, "#" là chú thích.
func Load(path string) (*Detector, error) {
	domains := DefaultDomains()

	if path != "" {
		path = filepath.Clean(path)

		st, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("lookalike protected file: %w", err)
		}

		if st.Size() > maxFileBytes {
			return nil, fmt.Errorf("lookalike protected file %s is larger than %d bytes", path, maxFileBytes)
		}

		b, err := os.ReadFile(path) // #nosec G304 -- đường dẫn do người vận hành cấu hình (LOOKALIKE_PROTECTED_FILE), không từ request
		if err != nil {
			return nil, fmt.Errorf("lookalike protected file: %w", err)
		}

		domains = append(domains, parseList(string(b))...)
	}

	return New(domains)
}

// parseList tách các dòng không rỗng, bỏ phần sau "#".
func parseList(s string) []string {
	var out []string

	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}

		if line = strings.TrimSpace(strings.TrimPrefix(line, bom)); line != "" {
			out = append(out, line)
		}
	}

	return out
}

// New dựng Detector cho danh sách domain. Mỗi domain được rút về domain đăng ký (eTLD+1). Domain trùng
// bị bỏ qua; hai domain có cùng skeleton thì domain đứng trước được dùng làm Of.
func New(domains []string) (*Detector, error) {
	t, err := sharedTable()
	if err != nil {
		return nil, err
	}

	d := &Detector{t: t, exact: map[string]struct{}{}, bySkel: map[string]int32{}, byLabel: map[string]int32{}}

	for _, raw := range domains {
		ascii, err := idna.Lookup.ToASCII(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), "."))
		if err != nil {
			return nil, fmt.Errorf("lookalike: invalid protected domain %q: %w", raw, err)
		}

		etld1, err := publicsuffix.EffectiveTLDPlusOne(ascii)
		if err != nil {
			return nil, fmt.Errorf("lookalike: protected domain %q has no registrable part: %w", raw, err)
		}

		if _, dup := d.exact[etld1]; dup {
			continue
		}

		var buf [512]byte

		sk := buf[:0]
		brandASCII, _, _ := strings.Cut(etld1, ".")
		brand := decodeLabel(brandASCII)

		for i, l := range strings.Split(etld1, ".") {
			if i > 0 {
				sk = append(sk, '.')
			}

			sk, _ = d.appendSkeleton(sk, decodeLabel(l))
		}

		idx := int32(len(d.list)) // #nosec G115 -- danh sách giới hạn bởi maxFileBytes, xa dưới MaxInt32
		d.list = append(d.list, protected{domain: etld1, brand: brand})
		d.exact[etld1] = struct{}{}

		if _, ok := d.bySkel[string(sk)]; !ok {
			d.bySkel[string(sk)] = idx
		}

		if utf8.RuneCountInString(brand) >= minLabelLen {
			lsk, _ := d.appendSkeleton(buf[:0], brand)
			if _, ok := d.byLabel[string(lsk)]; !ok {
				d.byLabel[string(lsk)] = idx
			}
		}
	}

	// Sau khi mọi skeleton thật đã có trong map, để biến thể không bao giờ chiếm chỗ của một domain bảo vệ khác.
	for i, p := range d.list {
		idx := int32(i) // #nosec G115 -- như trên
		_, suffix, _ := strings.Cut(p.domain, ".")
		addOneForI(d.bySkel, Skeleton(p.brand), "."+Skeleton(suffix), idx)

		if utf8.RuneCountInString(p.brand) >= minLabelLen {
			addOneForI(d.byLabel, Skeleton(p.brand), "", idx)
		}
	}

	return d, nil
}

// maxOneForI giới hạn số chữ "i" được xét mỗi thương hiệu (2^n biến thể).
const maxOneForI = 5

// addOneForI thêm các biến thể của brand có một số chữ "i" đổi thành "l": skeleton của "1" là "l", nên "1nstagram" thành
// "lnstagram". Lưu ^idx để lúc tra chỉ nhận khi chữ thật có "1" (xem resolve). Làm lúc khởi động, đường check không thêm lần tra nào.
func addOneForI(m map[string]int32, brand, suffix string, idx int32) {
	var at []int

	for i := range len(brand) {
		if brand[i] == 'i' && len(at) < maxOneForI {
			at = append(at, i)
		}
	}

	for set := 1; set < 1<<len(at); set++ {
		b := []byte(brand)

		for j, i := range at {
			if set&(1<<j) != 0 {
				b[i] = 'l'
			}
		}

		key := string(b) + suffix
		if _, ok := m[key]; !ok {
			m[key] = ^idx
		}
	}
}

// resolve đổi giá trị trong bySkel/byLabel thành chỉ số trong list. orig là label thương hiệu như đã gõ.
func resolve(idx int32, orig string) (int32, bool) {
	if idx >= 0 {
		return idx, true
	}

	return ^idx, strings.IndexByte(orig, '1') >= 0
}

// Len trả về số domain được bảo vệ.
func (d *Detector) Len() int { return len(d.list) }

// Protected cho biết host (ASCII, đã chuẩn hóa) có thuộc một domain được bảo vệ hay không (kể cả subdomain).
func (d *Detector) Protected(host string) bool {
	etld1, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return false
	}

	_, ok := d.exact[etld1]

	return ok
}

// ProtectedRegistrable như Protected nhưng nhận thẳng tên miền đăng ký (eTLD+1) người gọi đã tính, để không tra
// public suffix hai lần trên đường check. Chuỗi không phải một domain được bảo vệ (kể cả không phải eTLD+1) trả false.
func (d *Detector) ProtectedRegistrable(reg string) bool {
	_, ok := d.exact[reg]
	return ok
}

// CheckHost kiểm tra một hostname đã chuẩn hóa (chữ thường, IDN ở dạng punycode, không cổng, như
// normalize.ParseURL trả về). IP, host rỗng hoặc host thuộc domain được bảo vệ luôn cho Finding rỗng.
//
// Độ phức tạp O(len(host)) cộng tối đa maxLabels*maxWindow lần tra map; với host ASCII không cấp phát heap.
func (d *Detector) CheckHost(host string) Finding {
	if d == nil || host == "" || len(host) > 253 || strings.IndexByte(host, ':') >= 0 || host[0] == '[' {
		return Finding{}
	}

	if c := host[len(host)-1]; c >= '0' && c <= '9' {
		return Finding{} // IPv4 (TLD không bao giờ là số); netip.ParseAddr cấp phát error với host thường nên không dùng
	}

	ps, _ := publicsuffix.PublicSuffix(host)
	if len(ps) >= len(host) || host[len(host)-len(ps)-1] != '.' {
		return Finding{} // host chính là một public suffix (vd "com.vn"): không có domain đăng ký
	}

	rest := host[:len(host)-len(ps)-1]
	brandStart := strings.LastIndexByte(rest, '.') + 1

	if _, ok := d.exact[host[brandStart:]]; ok {
		return Finding{} // chính domain thật hoặc subdomain của nó (mail.google.com)
	}

	// Chia host thành label, chỉ giữ tối đa maxLabels label bên phải (label thương hiệu + suffix luôn nằm trong đó).
	var (
		labels       [maxLabels]string // dạng Unicode đã giải mã
		starts, ends [maxLabels]int    // vị trí skeleton từng label trong sk
		buf          [1024]byte
	)

	n := 0
	brandIdx := -1
	suffixLabels := strings.Count(ps, ".") + 1
	total := strings.Count(host, ".") + 1
	skip := max(total-maxLabels, 0)

	if total-suffixLabels-1 < skip {
		return Finding{} // không thể xảy ra với maxLabels >= 2, giữ để an toàn
	}

	sk := buf[:0]
	mixed := false
	pos := 0

	for i := 0; i < total; i++ {
		end := strings.IndexByte(host[pos:], '.')
		if end < 0 {
			end = len(host) - pos
		}

		l := host[pos : pos+end]
		pos += end + 1

		if i < skip {
			continue
		}

		if pos-end-1 == brandStart {
			brandIdx = n
		}

		labels[n] = decodeLabel(l)
		starts[n] = len(sk)

		var m bool

		sk, m = d.appendSkeleton(sk, labels[n])
		mixed = mixed || m
		ends[n] = len(sk)
		sk = append(sk, '.')
		n++
	}

	if brandIdx < 0 {
		return Finding{}
	}

	// 1. Cả domain đăng ký có cùng skeleton với domain bảo vệ: gmаil.com, rnomo.vn, g00gle.com.
	if idx, ok := d.bySkel[string(sk[starts[brandIdx]:ends[n-1]])]; ok {
		if idx, ok = resolve(idx, labels[brandIdx]); ok {
			return Finding{Of: d.list[idx].domain, Reason: ReasonConfusable}
		}
	}

	// 2. Label thương hiệu là bản giả, khác TLD: gmаil.net, g00gle.xyz.
	if idx, ok := d.labelMatch(sk[starts[brandIdx]:ends[brandIdx]], labels[brandIdx]); ok {
		return Finding{Of: d.list[idx].domain, Reason: ReasonConfusable}
	}

	// 3. Combo: một phần tách theo "-" của label thương hiệu là bản giả: login-gmаil.com.
	if brand := labels[brandIdx]; strings.IndexByte(brand, '-') >= 0 {
		tail := sk[len(sk):]

		for tok := range strings.SplitSeq(brand, "-") {
			if tok == "" {
				continue
			}

			tsk, _ := d.appendSkeleton(tail[:0], tok)
			if idx, ok := d.labelMatch(tsk, tok); ok {
				return Finding{Of: d.list[idx].domain, Reason: ReasonCombo}
			}

			tail = tsk[:0]
		}
	}

	// 4. Subdomain: domain bảo vệ (giống hệt hoặc bản giả) nằm bên trái domain đăng ký: gmail.com.evil.net.
	for i := 0; i < brandIdx; i++ {
		for j := i; j < brandIdx && j < i+maxWindow; j++ {
			if idx, ok := d.bySkel[string(sk[starts[i]:ends[j]])]; ok {
				if idx, ok = resolve(idx, labels[i]); ok {
					return Finding{Of: d.list[idx].domain, Reason: ReasonSubdomain}
				}
			}
		}

		if idx, ok := d.labelMatch(sk[starts[i]:ends[i]], labels[i]); ok {
			return Finding{Of: d.list[idx].domain, Reason: ReasonSubdomain}
		}
	}

	if mixed {
		return Finding{Reason: ReasonMixedScript}
	}

	return Finding{}
}

// labelMatch: skeleton của một label/phần label khớp label thương hiệu được bảo vệ, nhưng chữ thật khác
// (giống hệt thì không phải giả mạo: "google.net", "login-gmail.com" không bị gắn cờ ở bước này).
func (d *Detector) labelMatch(skel []byte, orig string) (int32, bool) {
	idx, ok := d.byLabel[string(skel)]
	if !ok {
		return 0, false
	}

	if idx, ok = resolve(idx, orig); !ok {
		return 0, false
	}

	p := d.list[idx]
	if orig == p.brand {
		return 0, false
	}

	if isASCII(orig) && len(p.brand) < minASCIILabelLen {
		return 0, false
	}

	return idx, true
}

// decodeLabel giải mã label punycode ("xn--...") về Unicode; label khác (hoặc punycode lỗi) giữ nguyên.
func decodeLabel(l string) string {
	if len(l) < 4 || !strings.EqualFold(l[:4], "xn--") {
		return l
	}

	u, err := idna.Punycode.ToUnicode(l)
	if err != nil {
		return l
	}

	return u
}

// appendSkeleton ghi skeleton của một label (đã giải mã) vào dst và cho biết label có trộn script không.
//
// skeleton = map confusable (bảng đã đóng) trên NFD của label, hạ chữ thường, bỏ dấu kết hợp. Đây là
// skeleton UTS #39 cộng thêm bước bỏ dấu (để "gmàil" ~ "gmail", vì dấu nhỏ rất khó thấy trên thanh địa chỉ).
// Label ASCII đi đường nhanh: một vòng byte với bảng [128]string, không cấp phát.
func (d *Detector) appendSkeleton(dst []byte, label string) ([]byte, bool) {
	if isASCII(label) {
		for i := 0; i < len(label); i++ {
			c := label[i]
			if v := d.t.ascii[c]; v != "" {
				dst = append(dst, v...)
			} else {
				dst = append(dst, c)
			}
		}

		return dst, false
	}

	var ss scriptSet

	for _, r := range norm.NFD.String(label) {
		ss.add(r)

		r = unicode.ToLower(r)
		if v, ok := d.t.m[r]; ok {
			dst = append(dst, v...)
		} else if !unicode.Is(unicode.Mn, r) {
			dst = utf8.AppendRune(dst, r)
		}
	}

	return dst, ss.mixed()
}

// Skeleton trả về dạng "nhìn giống" của một host hoặc một phần host: giải mã punycode từng label rồi map confusable như
// CheckHost. Dùng cho tìm kiếm ở trang admin, không dùng trên đường check.
func Skeleton(host string) string {
	t, err := sharedTable()
	if err != nil {
		return host // dữ liệu nhúng hỏng: New cũng báo lỗi này lúc khởi động
	}

	d := Detector{t: t}
	dst := make([]byte, 0, len(host)+8)

	for i, l := range strings.Split(host, ".") {
		if i > 0 {
			dst = append(dst, '.')
		}

		dst, _ = d.appendSkeleton(dst, decodeLabel(strings.ToLower(l)))
	}

	return string(dst)
}

// Unicode giải mã các label punycode trong host của một URL đã chuẩn hóa (host[/path]). Chuỗi rỗng nếu không có gì để giải mã.
func Unicode(value string) string {
	if !strings.Contains(value, "xn--") {
		return ""
	}

	host, path := value, ""
	if i := strings.IndexAny(value, "/?"); i >= 0 {
		host, path = value[:i], value[i:]
	}

	labels := strings.Split(host, ".")
	for i, l := range labels {
		labels[i] = decodeLabel(l)
	}

	if u := strings.Join(labels, "."); u != host {
		return u + path
	}

	return ""
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}

	return true
}
