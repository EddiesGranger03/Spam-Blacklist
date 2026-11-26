// Package urlrisk scores a URL STRING with transparent rules: a first, cheap triage so that only the links worth a
// closer look are warned about and queued for the AI team. It is not an AI and it never fetches anything, so "None"
// means "no suspicious sign in the string", never "safe".
//
// Speed is the contract: Assess runs on the check path. A URL with no signal costs one keyword pass over the string and
// a few map lookups; strings are only built for signals that actually fire.
//
// Score = 1 - product(1 - weight) over the signals (noisy-OR); >= DangerousScore is Dangerous, >= SuspiciousScore is
// Suspicious.
package urlrisk

import (
	"math"
	"net"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"

	"vsf/internal/lookalike"
)

// Level of a URL after scoring.
type Level uint8

// Levels, in increasing order of concern.
const (
	None Level = iota
	Suspicious
	Dangerous
)

func (l Level) String() string {
	switch l {
	case Dangerous:
		return "dangerous"
	case Suspicious:
		return "suspicious"
	default:
		return "none"
	}
}

// Thresholds on the score.
const (
	DangerousScore  = 0.60
	SuspiciousScore = 0.25
)

// Categories a signal can argue for ("" = generic risk).
const (
	Phishing = "phishing"
	Scam     = "scam"
	Malware  = "malware"
)

// Signal is one rule that fired.
type Signal struct {
	Name   string // rule, with its detail after ':' ("scam_keywords:nhanqua")
	Weight float64
	Cat    string
}

// Assessment is the result for one URL.
type Assessment struct {
	Level   Level
	Score   float64
	Trusted bool     // a protected well-known domain that does not host user content: not scored
	Signals []Signal // nil when nothing fired
}

// Input is a URL already split into parts. Host must be lower-case without port (punycode or Unicode both work).
type Input struct {
	Host, Port, Path, Query string
	Userinfo                bool // the URL as typed had "user@" before the host
	// Look is the lookalike finding for Host when the caller already computed it (HasLook), so it is not done twice.
	Look    lookalike.Finding
	HasLook bool
}

var (
	credentialWords = []string{"login", "signin", "logon", "verify", "verification", "otp", "xacminh", "xacthuc", "xac-minh",
		"xac-thuc", "password", "matkhau", "mat-khau", "secure", "account", "taikhoan", "confirm", "xacnhan", "update-info",
		"capnhat", "unlock", "mokhoa", "suspend", "khoatk", "wallet", "recover"}
	promoWords = []string{"khuyenmai", "khuyen-mai", "trungthuong", "trung-thuong", "nhanqua", "nhan-qua", "quatang",
		"qua-tang", "giftcard", "freegift", "free-gift", "voucher", "hoantien", "hoan-tien", "vaytien", "vay-tien",
		"kiemtien", "kiem-tien", "nohu", "taixiu", "tai-xiu", "casino", "jackpot", "airdrop", "lixi", "quay-so", "quayso",
		"tuyendung-online", "congviec-online", "bonus", "winner", "prize"}
	riskyTLDs = set("xyz", "top", "click", "zip", "mov", "icu", "cyou", "buzz", "gq", "cf", "tk", "ml", "ga", "work",
		"rest", "sbs", "cfd", "monster", "loan", "men", "bid", "win", "vip", "live")
	// No ".com": a path ending in ".com" is usually an e-mail address or a domain, not a DOS executable.
	execExts = []string{".exe", ".apk", ".scr", ".msi", ".bat", ".cmd", ".jar", ".ps1", ".vbs", ".lnk", ".pif", ".dll", ".hta"}
	// docExts: harmless-looking extension placed before an executable one (invoice.pdf.exe).
	docExts    = []string{".pdf", ".doc", ".docx", ".xls", ".xlsx", ".jpg", ".png", ".txt", ".zip"}
	shorteners = set("bit.ly", "tinyurl.com", "goo.gl", "is.gd", "cutt.ly", "rb.gy", "shorturl.at", "ow.ly", "t.ly", "s.id",
		"tiny.cc", "bom.so", "v.gd", "buff.ly", "rebrand.ly", "shorturl.asia")

	// Hosts whose content is published by their users: living under a well-known domain says nothing about a page.
	// An entry matches the host itself and every subdomain of it.
	userContentHosts = set("sites.google.com", "docs.google.com", "drive.google.com", "forms.gle", "script.google.com",
		"storage.googleapis.com", "translate.goog", "appspot.com", "web.app", "firebaseapp.com", "blogspot.com",
		"onedrive.live.com", "1drv.ms", "sharepoint.com", "azurewebsites.net", "web.core.windows.net",
		"blob.core.windows.net", "amazonaws.com", "dl.dropboxusercontent.com", "cdn.discordapp.com",
		"media.discordapp.net", "githubusercontent.com", "github.io", "gitlab.io", "pages.dev", "workers.dev",
		"vercel.app", "netlify.app", "herokuapp.com", "glitch.me", "wordpress.com", "wixsite.com", "weebly.com")
)

func set(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, it := range items {
		m[it] = true
	}

	return m
}

// SharedHost reports whether host itself is a service shared by many publishers: blocking it as a whole domain would
// block all of them.
func SharedHost(host string) bool { return userContentHosts[host] }

// UserContent reports whether host (or a parent of it) publishes content written by its users.
func UserContent(host string) bool {
	for {
		if userContentHosts[host] {
			return true
		}

		i := strings.IndexByte(host, '.')
		if i < 0 {
			return false
		}

		host = host[i+1:]
	}
}

// Analyzer scores URLs. It is immutable after New and safe for concurrent use.
type Analyzer struct {
	det    *lookalike.Detector
	brands map[string]string // brand label -> protected domain
	words  *matcher
}

// New builds an Analyzer around a lookalike detector (its protected domains are the trusted list and the brands).
// brandDomains is the list the brand names are taken from, normally lookalike.DefaultDomains().
func New(det *lookalike.Detector, brandDomains []string) *Analyzer {
	words := make([]string, 0, len(credentialWords)+len(promoWords))
	words = append(append(words, credentialWords...), promoWords...)

	// brand label (first label of the registrable domain, length >= 5) -> domain
	brands := map[string]string{}

	for _, dom := range brandDomains {
		if l := regLabel(registrable(dom)); len(l) >= 5 {
			if _, ok := brands[l]; !ok {
				brands[l] = dom
			}
		}
	}

	return &Analyzer{det: det, brands: brands, words: newMatcher(words)}
}

// Assess scores one URL. O(length of the URL).
func (a *Analyzer) Assess(in Input) Assessment {
	host := in.Host
	if host == "" {
		return Assessment{}
	}

	ip := isIPHost(host)

	reg := host
	if !ip {
		reg = registrable(host)
	}

	var buf [8]Signal

	sigs := buf[:0]
	add := func(name string, w float64, cat string) { sigs = append(sigs, Signal{name, w, cat}) }

	if in.Userinfo {
		add("userinfo@", 0.45, Phishing)
	}

	userContent := !ip && UserContent(host)
	protected := !ip && a.det.ProtectedRegistrable(reg)

	if protected && !userContent && !in.Userinfo {
		return Assessment{Trusted: true}
	}

	if userContent {
		add("user_content_host", 0.10, "")
	}

	if ip {
		add("ip_host", 0.5, Phishing)
	}

	puny := hasPunycodeLabel(host)
	if puny {
		add("punycode", 0.4, Phishing)
	}

	if !isASCII(host) {
		add("non_ascii_host", 0.3, Phishing)
	}

	look := in.Look
	if !in.HasLook && !ip {
		look = a.det.CheckHost(host)
	}

	if look.Found() {
		name := "lookalike:" + string(look.Reason)
		if look.Of != "" {
			name += ":" + look.Of
		}

		w := 0.7
		if look.Reason == lookalike.ReasonMixedScript {
			w = 0.5
		}

		add(name, w, Phishing)
	} else if !ip {
		// Protected brand in the subdomain or glued to another registrable domain (vietcombank.com.vn.evil.test).
		// The root of a hosting service (github.io) carries its own name; a page under it (paypal.github.io) does not.
		if b := a.brandOutsidePlace(host, reg, protected || SharedHost(host)); b != "" {
			add("brand_in_subdomain:"+b, 0.55, Phishing)
		}
	}

	// Keywords in host, path and query, each word counted once, at most three per family.
	var found wordSet

	a.words.find(host, &found)
	a.words.find(in.Path, &found)
	a.words.find(in.Query, &found)

	if found != (wordSet{}) {
		if names, n := a.wordNames(found, 0, len(credentialWords)); n > 0 {
			add("credential_keywords:"+names, [...]float64{0, 0.2, 0.35, 0.6}[n], Phishing)
		}

		if names, n := a.wordNames(found, len(credentialWords), len(a.words.words)); n > 0 {
			add("scam_keywords:"+names, math.Min(0.3*float64(n), 0.6), Scam)
		}
	}

	if ext, base := execExt(in.Path); ext != "" {
		add("exec_path:"+ext, 0.65, Malware)

		for _, d := range docExts {
			if hasSuffixFold(base, d) {
				add("double_extension", 0.2, Malware)
				break
			}
		}
	}

	if !ip {
		if i := strings.LastIndexByte(host, '.'); i >= 0 && riskyTLDs[host[i+1:]] {
			add("risky_tld:."+host[i+1:], 0.25, "")
		}

		if shorteners[reg] {
			add("url_shortener", 0.3, "")
		}

		// Shape of the name. Punycode labels are left out: their length, digits and hyphens come from the encoding, so an
		// ordinary Thai or Russian domain would look generated.
		size, hyphens := len(host), 0
		if puny {
			size, hyphens = plainShape(host)
		} else {
			hyphens = strings.Count(host, "-")
		}

		if size > 40 {
			add("long_host", 0.2, "")
		} else if size > 30 {
			add("long_host", 0.12, "")
		}

		if rl := regLabel(reg); len(rl) >= 6 && !strings.HasPrefix(rl, "xn--") && digits(rl)*10 >= len(rl)*3 {
			add("many_digits", 0.2, "")
		}

		if hyphens >= 3 {
			add("many_hyphens", 0.2, "")
		} else if hyphens == 2 {
			add("hyphens", 0.1, "")
		}

		if strings.Count(host, ".") >= 4 {
			add("deep_subdomains", 0.15, "")
		}
	}

	if in.Port != "" && in.Port != "80" && in.Port != "443" {
		add("odd_port:"+in.Port, 0.1, "")
	}

	if len(sigs) == 0 {
		return Assessment{}
	}

	res := Score(sigs)
	res.Signals = append([]Signal(nil), sigs...) // buf lives on the stack

	return res
}

// Score combines signals into a level and a score (noisy-OR). It does not keep sigs.
func Score(sigs []Signal) Assessment {
	rest := 1.0
	for _, s := range sigs {
		rest *= 1 - s.Weight
	}

	score := math.Round((1-rest)*100) / 100

	a := Assessment{Score: score}

	switch {
	case score >= DangerousScore:
		a.Level = Dangerous
	case score >= SuspiciousScore:
		a.Level = Suspicious
	}

	return a
}

// Category picks the malicious category with the largest summed weight; ties go malware > phishing > scam. With only
// generic signals (risky TLD, long host) the neutral choice is scam.
func Category(sigs []Signal) string {
	var m, p, s float64

	for _, x := range sigs {
		switch x.Cat {
		case Malware:
			m += x.Weight
		case Phishing:
			p += x.Weight
		case Scam:
			s += x.Weight
		}
	}

	switch {
	case m == 0 && p == 0 && s == 0:
		return Scam
	case m >= p && m >= s:
		return Malware
	case p >= s:
		return Phishing
	default:
		return Scam
	}
}

// Reasons lists the fired rules, strongest first.
func (a Assessment) Reasons() []string {
	if len(a.Signals) == 0 {
		return nil
	}

	s := append([]Signal(nil), a.Signals...)

	for i := 1; i < len(s); i++ { // insertion sort: at most a dozen signals, stable
		for j := i; j > 0 && s[j].Weight > s[j-1].Weight; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}

	out := make([]string, len(s))
	for i, x := range s {
		out[i] = x.Name + "(+" + strconv.FormatFloat(x.Weight, 'f', 2, 64) + ")"
	}

	return out
}

// wordNames joins (with ',') up to three of the found words with index in [from, to) and returns how many it took.
func (a *Analyzer) wordNames(found wordSet, from, to int) (string, int) {
	names, n := "", 0

	for i := from; i < to && n < 3; i++ {
		if found[i>>6]&(1<<(i&63)) == 0 {
			continue
		}

		if n > 0 {
			names += ","
		}

		names += a.words.words[i]
		n++
	}

	return names, n
}

// brandOutsidePlace returns the protected domain whose name shows up outside the real registrable name:
// "vietcombank.com.vn.xacthuc.test" -> vietcombank.com.vn, "paypal-login.test" -> paypal.com. "" when none.
// ownBrand: reg is a protected domain (user content under it, sites.google.com) or the root of a hosting service, so
// its own name is no signal.
func (a *Analyzer) brandOutsidePlace(host, reg string, ownBrand bool) string {
	if len(host) > len(reg)+1 {
		sub := host[:len(host)-len(reg)-1]

		// At most maxLabels leading positions: a hostile host with hundreds of labels must stay cheap.
		const maxLabels = 10

		for start, n := 0, 0; start < len(sub) && n < maxLabels; n++ {
			end := nextDot(sub, start)
			if b := a.brands[sub[start:end]]; b != "" {
				return b
			}

			// A whole protected domain inside the subdomain part ("gmail.com.evil.test").
			for e, k := end, 0; e < len(sub) && k < 3; k++ {
				e = nextDot(sub, e+1)
				if cand := sub[start:e]; a.det.ProtectedRegistrable(cand) {
					return cand
				}
			}

			start = end + 1
		}
	}

	if ownBrand {
		return ""
	}

	// Brand glued with hyphens to other words in the registrable label ("paypal-login", "login-momo").
	label := regLabel(reg)
	for start := 0; start < len(label); {
		end := strings.IndexByte(label[start:], '-')
		if end < 0 {
			end = len(label)
		} else {
			end += start
		}

		if b := a.brands[label[start:end]]; b != "" {
			return b
		}

		start = end + 1
	}

	return ""
}

func nextDot(s string, from int) int {
	if from >= len(s) {
		return len(s)
	}

	if i := strings.IndexByte(s[from:], '.'); i >= 0 {
		return from + i
	}

	return len(s)
}

func registrable(host string) string {
	if r, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
		return r
	}

	return host
}

// regLabel is the registrable domain without its public suffix ("shop-x" for shop-x.com.vn).
func regLabel(reg string) string {
	if i := strings.IndexByte(reg, '.'); i > 0 {
		return reg[:i]
	}

	return reg
}

// IsIPHost reports whether h (lower-case, without port or brackets) is an IP: dotted quad, IPv6 literal, or the
// decimal/hex integer forms browsers accept as IPv4.
func IsIPHost(h string) bool { return h != "" && isIPHost(h) }

// isIPHost: a domain name never ends in a digit-only label, so most hosts are rejected without parsing.
func isIPHost(h string) bool {
	if strings.IndexByte(h, ':') >= 0 {
		return net.ParseIP(h) != nil
	}

	if strings.HasPrefix(h, "0x") && len(h) > 2 {
		return strings.Trim(h[2:], "0123456789abcdef") == ""
	}

	if last := h[len(h)-1]; last < '0' || last > '9' {
		return false
	}

	if strings.IndexByte(h, '.') < 0 {
		return len(h) >= 8 && digits(h) == len(h)
	}

	return net.ParseIP(h) != nil
}

func hasPunycodeLabel(h string) bool {
	return strings.HasPrefix(h, "xn--") || strings.Contains(h, ".xn--")
}

// plainShape returns the length (dots included) and the hyphen count of host without its "xn--" labels. No allocation.
func plainShape(host string) (size, hyphens int) {
	for more := true; more; {
		var label string

		label, host, more = strings.Cut(host, ".")
		if !strings.HasPrefix(label, "xn--") {
			size += len(label) + 1
			hyphens += strings.Count(label, "-")
		}
	}

	return max(size-1, 0), hyphens
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}

	return true
}

func digits(s string) int {
	n := 0

	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			n++
		}
	}

	return n
}

func hasSuffixFold(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

// execExt returns the executable extension of the last path segment and the path without it.
func execExt(path string) (ext, base string) {
	seg := path
	if i := strings.LastIndexByte(seg, '/'); i >= 0 {
		seg = seg[i+1:]
	}

	if strings.IndexByte(seg, '.') < 0 {
		return "", ""
	}

	for _, e := range execExts {
		if hasSuffixFold(seg, e) {
			return e, path[:len(path)-len(e)]
		}
	}

	return "", ""
}

// SplitNormalized splits a canonical URL value ("host[:port]/path?query", normalize.URLParts.Full) without allocating.
// An IPv6 host is returned without brackets.
func SplitNormalized(s string) (host, port, path, query string) {
	if i := strings.IndexByte(s, '?'); i >= 0 {
		s, query = s[:i], s[i+1:]
	}

	if i := strings.IndexByte(s, '/'); i >= 0 {
		s, path = s[:i], s[i:]
	}

	if strings.HasPrefix(s, "[") {
		if i := strings.IndexByte(s, ']'); i > 0 {
			return s[1:i], strings.TrimPrefix(s[i+1:], ":"), path, query
		}
	}

	if i := strings.LastIndexByte(s, ':'); i >= 0 {
		return s[:i], s[i+1:], path, query
	}

	return s, "", path, query
}

// HasUserinfo reports whether the URL as typed carries "user@" before its host (normalization removes it).
func HasUserinfo(raw string) bool {
	if strings.IndexByte(raw, '@') < 0 {
		return false
	}

	if i := strings.Index(raw, "//"); i >= 0 && i <= 10 { // "https://", "//"
		raw = raw[i+2:]
	}

	if i := strings.IndexAny(raw, "/\\?#"); i >= 0 {
		raw = raw[:i]
	}

	return strings.IndexByte(raw, '@') >= 0
}
