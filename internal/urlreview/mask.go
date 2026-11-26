// Package urlreview moves unlisted URLs from the check path to the AI review queue in the background: the check path
// only drops them into a bounded channel; this package masks, de-duplicates and writes them in batches.
package urlreview

import (
	"net/url"
	"strings"

	"vsf/internal/normalize"
	"vsf/internal/urlrisk"
)

const (
	masked      = "***"
	maxQueryKey = 40 // longer parameter names are treated as secrets
)

// Mask prepares a canonical URL value ("host[:port]/path?query") for storage and for the AI team:
//
//   - every query value is replaced by "***" (tokens, e-mails, session ids never leave the server); a value that is
//     itself a link keeps only its host ("link:evil.example"), because that is the open-redirect signal;
//   - a parameter without "=" may itself be a token and is replaced entirely, as are very long parameter names.
//
// target is what gets blocked if the AI says the link is malicious: host and path without any parameter, with the
// match type to use. (The masked URL itself would match no real link.) Path segments are not masked.
func Mask(canonical string) (maskedURL, target string, matchType normalize.MatchType) {
	base, query, hasQuery := strings.Cut(canonical, "?")

	_, port, path, _ := urlrisk.SplitNormalized(base)

	switch {
	case hasQuery:
		// exact without a query matches this path with every query.
		matchType = normalize.MatchExact
	case (path != "" || port != "") && strings.Count(path, "/") <= normalize.MaxPathDepth:
		matchType = normalize.MatchPrefix
	case path != "" || port != "":
		matchType = normalize.MatchExact
	default:
		matchType = normalize.MatchDomain
	}

	if !hasQuery {
		return base, base, matchType
	}

	parts := strings.Split(query, "&")
	for i, p := range parts {
		k, v, ok := strings.Cut(p, "=")

		switch {
		case !ok:
			parts[i] = masked
		default:
			if len(k) > maxQueryKey {
				k = masked
			}

			switch h := linkHost(v); {
			case v == "":
				parts[i] = k + "="
			case h != "":
				parts[i] = k + "=link:" + h
			default:
				parts[i] = k + "=" + masked
			}
		}
	}

	return base + "?" + strings.Join(parts, "&"), base, matchType
}

// linkHost returns the host of a query value that is an absolute or protocol-relative web link, else "".
func linkHost(v string) string {
	d, err := url.QueryUnescape(v)
	if err != nil {
		return ""
	}

	l := strings.ToLower(strings.TrimSpace(d))
	if !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") && !strings.HasPrefix(l, "//") {
		return ""
	}

	u, err := url.Parse(l)
	if err != nil {
		return ""
	}

	h := u.Hostname()
	if h == "" || len(h) > 253 || strings.ContainsAny(h, " \n\r\t&=?#") {
		return ""
	}

	return h
}
