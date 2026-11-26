package normalize

import "strings"

// NormalizeEntry chuẩn hóa giá trị khi tạo hoặc nhập entry và trả về Key tương ứng.
func NormalizeEntry(t Type, m MatchType, raw, region string) (Key, error) {
	switch t {
	case TypePhone:
		if m != "" && m != MatchExact {
			return Key{}, invalidf("phone only supports match_type %q", MatchExact)
		}

		e164, err := Phone(raw, region)
		if err != nil {
			return Key{}, err
		}

		return MakeKey(TypePhone, MatchExact, e164), nil

	case TypeURL:
		p, err := ParseURL(raw)
		if err != nil {
			return Key{}, err
		}

		if len(p.Full()) > MaxURLLength {
			// Dạng chuẩn có thể dài hơn đầu vào (ký tự Unicode thành %XX). Giá trị lưu phải parse lại được, nếu không
			// migration sau này (CanonicalURLValue) không đọc được nó.
			return Key{}, invalidf("url is too long once normalized")
		}

		if m == "" {
			m = MatchDomain
		}

		switch m {
		case MatchDomain:
			if p.Path != "" || p.Query != "" || p.Port != "" {
				return Key{}, invalidf("domain entry must be a host only (no path, query or port)")
			}

			if domainDepth(p.Hostname) > MaxDomainDepth {
				return Key{}, invalidf("domain entry has more than %d labels in front of the registrable domain", MaxDomainDepth)
			}

			return MakeKey(TypeURL, MatchDomain, p.Hostname), nil

		case MatchPrefix:
			if p.Query != "" {
				return Key{}, invalidf("prefix entry must not contain a query")
			}

			if pathDepth(p.Path) > MaxPathDepth {
				// Candidates chỉ sinh MaxPathDepth tầng tiền tố, nên entry sâu hơn sẽ không bao giờ khớp: từ chối ngay
				// thay vì lưu một entry chết (xem pathDepth).
				return Key{}, invalidf("prefix entry has more than %d path segments; use match_type exact or a shorter prefix", MaxPathDepth)
			}

			return MakeKey(TypeURL, MatchPrefix, p.Host()+p.Path), nil

		case MatchExact:
			return MakeKey(TypeURL, MatchExact, p.Full()), nil

		default:
			return Key{}, invalidf("unknown match_type %q", m)
		}

	default:
		return Key{}, invalidf("unknown type %q", t)
	}
}

// Candidates trả về giá trị đã chuẩn hóa và danh sách khóa ứng viên để tra cứu.
func Candidates(t Type, raw, region string) (string, []Key, error) {
	switch t {
	case TypePhone:
		e164, err := Phone(raw, region)
		if err != nil {
			return "", nil, err
		}

		return e164, []Key{MakeKey(TypePhone, MatchExact, e164)}, nil

	case TypeURL:
		p, err := ParseURL(raw)
		if err != nil {
			return "", nil, err
		}

		return p.Full(), urlCandidates(p), nil

	default:
		return "", nil, invalidf("unknown type %q", t)
	}
}

// maxURLCandidates là số khóa tối đa urlCandidates có thể sinh: exact (2 host x 2 path x có/không query), prefix
// (2 x 2 x (MaxPathDepth+1) tầng) và domain (host + tối đa MaxDomainDepth+1 domain cha).
const maxURLCandidates = 2*2*2 + 2*2*(MaxPathDepth+1) + MaxDomainDepth + 2

// urlCandidates sinh các khóa tra cứu của một URL đã chuẩn hóa. keys[0] luôn là khóa exact của p.Full() (checker dùng nó
// làm khóa cache). Ngoài dạng chuẩn host+path, hàm còn sinh hai biến thể để chặn các cách lách đã đo được:
//
//   - host không port khi URL có port lạ ("luadao.com:8080/x" vẫn khớp entry "luadao.com/x"; entry ghi port thì chỉ khớp port đó);
//   - path coi "%2f" là "/" (decodedSlashPath), vì server giải mã %2F thấy "/x%2Fy" là "/x/y".
//
// Với URL có query, khóa exact không query (host+path) cũng được sinh: entry exact không query khớp path đó với mọi query
// ("evil.exe?download=1" vẫn tải đúng file), còn entry exact có query chỉ khớp đúng bộ query đã chuẩn hóa.
//
// Các biến thể chỉ THÊM khóa, không đổi khóa của dạng chuẩn, nên mọi entry đã lưu vẫn khớp như cũ.
// Mọi khóa biến thể (host bỏ port, path giải mã %2f, exact bỏ query) mang Broadened = true: chúng chỉ được dùng để khớp
// BLACKLIST. WHITELIST chỉ thắng khi khớp bằng khóa nguyên gốc (WhitelistEligible), nếu không whitelist exact
// "site.com/redirect" sẽ cho qua "site.com/redirect?to=evil.com" (open redirect). Khi khử trùng, khóa gốc luôn được
// thêm trước nên một giá trị vừa là gốc vừa là biến thể giữ cờ gốc.
// Độ phức tạp: O(len(URL)) để tìm ranh giới + O(tổng độ dài các khóa) để băm, số khóa <= maxURLCandidates.
func urlCandidates(p URLParts) []Key {
	full := p.Full()
	hosts := []string{p.Host()}

	if p.Port != "" {
		hosts = append(hosts, URLParts{Hostname: p.Hostname}.Host())
	}

	paths := []string{p.Path}
	if alt, ok := decodedSlashPath(p.Path); ok {
		paths = append(paths, alt)
	}

	chain := domainChain(p.Hostname)
	depth := min(pathDepth(p.Path), MaxPathDepth)
	keys := make([]Key, 0, len(hosts)*len(paths)*(depth+3)+len(chain))
	keys = append(keys, MakeKey(TypeURL, MatchExact, full))

	// Chỉ cần khử trùng khi có biến thể (hai chuỗi tiền tố của path và path giải mã %2f thường trùng phần đầu).
	// seen: giá trị -> vị trí trong keys. Khi trùng, cờ được gộp: khóa thuộc cách hiểu gốc thì không Broadened, và thuộc
	// cách hiểu giải mã %2f (decoded) nếu bất kỳ lần thêm nào thuộc cách hiểu đó.
	var seen map[string]int
	if len(hosts)*len(paths) > 1 {
		seen = make(map[string]int, maxURLCandidates)
		seen["e|"+full] = 0
	}

	add := func(m MatchType, v string, broadened, decoded bool) {
		if seen != nil {
			id := string(m[0]) + "|" + v
			if i, dup := seen[id]; dup {
				keys[i].Broadened = keys[i].Broadened && broadened
				keys[i].decoded = keys[i].decoded || decoded

				return
			}

			seen[id] = len(keys)
		} else if m == MatchExact && v == full {
			return
		}

		k := MakeKey(TypeURL, m, v)
		k.Broadened, k.decoded = broadened, decoded
		keys = append(keys, k)
	}

	for hi, h := range hosts {
		for pi, path := range paths {
			variant, decoded := hi > 0 || pi > 0, hi == 0 && pi > 0
			if p.Query != "" {
				add(MatchExact, h+path+"?"+p.Query, variant, decoded)
				add(MatchExact, h+path, true, decoded) // exact bỏ query: chỉ cho BLACKLIST
			} else {
				add(MatchExact, h+path, variant, decoded)
			}
		}
	}

	var buf []string

	for hi, h := range hosts {
		for pi, path := range paths {
			buf = appendPathPrefixes(buf[:0], h, path)
			for _, pre := range buf {
				add(MatchPrefix, pre, hi > 0 || pi > 0, hi == 0 && pi > 0)
			}
		}
	}

	for _, d := range chain {
		keys = append(keys, MakeKey(TypeURL, MatchDomain, d))
	}

	return keys
}

// WhitelistEligible cho biết một entry WHITELIST (matchType, value) có được phép thắng với tập khóa keys hay không.
// Entry BLACKLIST thì khớp qua mọi khóa; WHITELIST phải:
//
//  1. khớp một khóa KHÔNG Broadened (khóa của chính URL, không qua host bỏ port hay exact bỏ query), và
//  2. nếu URL có cách hiểu thứ hai (path coi %2f là "/"), entry prefix/exact cũng phải khớp cách hiểu đó: whitelist chỉ
//     thắng khi URL an toàn với CẢ server giải mã lẫn không giải mã %2F. Nếu không, "site.com/safe/a%2f..%2f..%2fevil"
//     (server giải mã thấy "/evil") sẽ được whitelist prefix "site.com/safe" cho qua. Entry domain không phụ thuộc path.
//
// O(len(keys)).
func WhitelistEligible(keys []Key, matchType, value string) bool {
	orig, dec, hasDecoded := false, false, false

	for _, k := range keys {
		hasDecoded = hasDecoded || k.decoded

		if string(k.MatchType) == matchType && k.Value == value {
			orig = orig || !k.Broadened
			dec = dec || k.decoded
		}
	}

	if !orig {
		return false
	}

	return matchType == string(MatchDomain) || !hasDecoded || dec
}

// URLEntryWithinLimits cho biết một entry url đã lưu (giá trị chuẩn) có nằm trong giới hạn mà Candidates bao phủ đầy đủ
// hay không: entry prefix tối đa MaxPathDepth tầng, entry domain tối đa MaxDomainDepth nhãn trước eTLD+1. Entry tạo
// trước khi có giới hạn có thể vượt; migration dùng hàm này để báo các entry đó cho admin thay vì để chúng chết lặng lẽ.
func URLEntryWithinLimits(m MatchType, canonical string) bool {
	switch m {
	case MatchPrefix:
		i := strings.IndexByte(canonical, '/')
		return i < 0 || pathDepth(canonical[i:]) <= MaxPathDepth
	case MatchDomain:
		return domainDepth(canonical) <= MaxDomainDepth
	}

	return true
}

// CanonicalURLValue chuẩn hóa lại giá trị đã lưu của một entry url (chuỗi "host/path[?query]" mà NormalizeEntry tạo trước đó)
// theo luật hiện tại. Hàm dùng cho migration dữ liệu một lần sau khi đổi luật path (M9): các dòng lưu theo luật cũ có hash và chỉ mục blind
// không còn khớp với những gì Candidates tính ra. Entry domain chỉ giữ host nên được trả về không đổi.
func CanonicalURLValue(m MatchType, stored string) (string, error) {
	if m == MatchDomain {
		// Entry domain chỉ giữ host. Host có thể là IP (IPv6 cần dấu ngoặc vuông để ParseURL đọc được).
		raw := "http://" + stored
		if strings.Contains(stored, ":") {
			raw = "http://[" + stored + "]"
		}

		p, err := ParseURL(raw)
		if err != nil {
			return "", err
		}

		return p.Hostname, nil
	}

	if m != MatchPrefix && m != MatchExact {
		return stored, nil
	}

	p, err := ParseURL(stored)
	if err != nil {
		return "", err
	}

	if m == MatchPrefix {
		return p.Host() + p.Path, nil
	}

	return p.Full(), nil
}
