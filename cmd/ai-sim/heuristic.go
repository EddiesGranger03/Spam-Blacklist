package main

import (
	"fmt"
	"math"
	"net/url"
	"strings"

	"golang.org/x/net/publicsuffix"

	"vsf/internal/lookalike"
	"vsf/internal/urlrisk"
)

// The offline "heuristic" mode: the same rules the server uses for its pre-screening (internal/urlrisk), turned into
// the verdict format of POST /v1/ai/verdicts.

// Verdict values accepted by POST /v1/ai/verdicts.
const (
	vScam       = "scam"
	vPhishing   = "phishing"
	vMalware    = "malware"
	vSuspicious = "suspicious"
	vSafe       = "safe"
)

// Signal is one rule that fired.
type Signal = urlrisk.Signal

// Decision is the verdict for one URL string.
type Decision struct {
	Verdict    string
	Confidence float64
	Score      float64
	Reason     string
	Signals    []Signal
}

// Analyzer scores URL strings. It never fetches anything: input is the string only.
type Analyzer struct{ rules *urlrisk.Analyzer }

// NewAnalyzer builds an Analyzer that knows the protected-brand list of internal/lookalike.
func NewAnalyzer() (*Analyzer, error) {
	d, err := lookalike.New(lookalike.DefaultDomains())
	if err != nil {
		return nil, err
	}

	return &Analyzer{rules: urlrisk.New(d, lookalike.DefaultDomains())}, nil
}

// Analyze scores raw (a URL with or without scheme) and returns the verdict.
func (a *Analyzer) Analyze(raw string) Decision {
	p := parseLoose(raw)
	if p.host == "" {
		return Decision{Verdict: vSuspicious, Confidence: 0.4, Score: 0.4, Reason: "heuristic: cannot parse host from URL string"}
	}

	res := a.rules.Assess(urlrisk.Input{Host: p.host, Port: p.port, Path: p.path, Query: p.query, Userinfo: p.userinfo})
	if res.Trusted {
		reg, err := publicsuffix.EffectiveTLDPlusOne(p.host)
		if err != nil {
			reg = p.host
		}

		return Decision{Verdict: vSafe, Confidence: 0.99, Reason: "heuristic: protected well-known domain " + reg}
	}

	return decide(res.Signals)
}

// decide turns signals into a verdict.
func decide(sigs []Signal) Decision {
	res := urlrisk.Score(sigs)
	res.Signals = sigs
	d := Decision{Score: res.Score, Signals: sigs}

	switch res.Level {
	case urlrisk.Dangerous:
		d.Verdict = urlrisk.Category(sigs) // "phishing", "scam" or "malware": the verdict names of the API
		d.Confidence = math.Min(0.99, round2(0.5+res.Score*0.5))
	case urlrisk.Suspicious:
		d.Verdict = vSuspicious
		d.Confidence = res.Score
	default:
		d.Verdict = vSafe
		d.Confidence = math.Max(0.55, math.Min(0.98, round2(0.98-res.Score)))
	}

	if len(sigs) == 0 {
		d.Reason = fmt.Sprintf("heuristic: no risk signals (score=%.2f)", res.Score)
		return d
	}

	d.Reason = fmt.Sprintf("heuristic score=%.2f: %s", res.Score, strings.Join(res.Reasons(), ", "))
	if len(d.Reason) > 900 {
		d.Reason = strings.ToValidUTF8(d.Reason[:900], "")
	}

	return d
}

type parsed struct {
	host, port, path, query string
	userinfo                bool
}

// parseLoose accepts a URL with or without scheme. It never errors: unparsable input gives an empty host.
func parseLoose(raw string) parsed {
	s := strings.TrimSpace(raw)
	if s == "" {
		return parsed{}
	}

	if !strings.Contains(s, "://") {
		s = "http://" + strings.TrimPrefix(s, "//")
	}

	u, err := url.Parse(s)
	if err != nil {
		return parsed{}
	}

	h := u.Hostname()

	return parsed{host: strings.TrimSuffix(strings.ToLower(h), "."), port: u.Port(), path: u.Path, query: u.RawQuery, userinfo: u.User != nil}
}

func isIPHost(h string) bool { return urlrisk.IsIPHost(h) }

func round2(f float64) float64 { return math.Round(f*100) / 100 }
