package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// admin is a minimal admin-UI client (cookie session + CSRF), same technique as cmd/risktest.
type admin struct {
	base, csrf string
	c          *http.Client
}

func newAdmin(base string) *admin {
	jar, _ := cookiejar.New(nil)

	return &admin{base: strings.TrimRight(base, "/"), c: &http.Client{Jar: jar, Timeout: 20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (a *admin) do(method, path string, f url.Values, hdr map[string]string) (int, string, error) {
	var body io.Reader
	if f != nil {
		body = strings.NewReader(f.Encode())
	}

	req, err := http.NewRequest(method, a.base+path, body)
	if err != nil {
		return 0, "", err
	}

	if f != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	for k, v := range hdr {
		req.Header.Set(k, v)
	}

	resp, err := a.c.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))

	return resp.StatusCode, string(b), nil
}

var csrfRe = regexp.MustCompile(`X-CSRF-Token":"([^"]*)`)

func (a *admin) login(email, pass string) error {
	code, _, err := a.do("POST", "/admin/login", url.Values{"email": {email}, "password": {pass}}, nil)
	if err != nil || code != http.StatusSeeOther {
		return fmt.Errorf("admin login failed: code %d err %v", code, err)
	}

	_, page, err := a.do("GET", "/admin/entries", nil, nil)
	if err != nil {
		return err
	}

	m := csrfRe.FindStringSubmatch(page)
	if m == nil {
		return fmt.Errorf("no CSRF token on /admin/entries")
	}

	a.csrf = m[1]

	return nil
}

var keyRe = regexp.MustCompile(`vsf_[a-z0-9]{8}_[a-z0-9]{32}`)

// cmdSetup logs in as admin, creates an API key with scopes check+ai_write and prints it (and only it) to stdout.
func cmdSetup(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	node := fs.String("node", "http://127.0.0.1:8080", "server URL")
	email := fs.String("email", "admin@multi.test", "admin email")
	pass := fs.String("pass", "ChangeMe-12345", "admin password")
	maxBatch := fs.String("max-batch", "1000", "key max batch size")

	if err := fs.Parse(args); err != nil {
		return err
	}

	a := newAdmin(*node)
	if err := a.login(*email, *pass); err != nil {
		return err
	}

	_, page, err := a.do("POST", "/admin/apikeys", url.Values{
		"name":      {fmt.Sprintf("ai-sim-%d", rand.IntN(1_000_000))}, // #nosec G404 -- test key name, not a secret
		"rps_limit": {"1000000"}, "daily_quota": {"0"}, "expires_days": {""}, "max_batch": {*maxBatch},
		"scopes": {"check", "ai_write"},
	}, map[string]string{"X-CSRF-Token": a.csrf, "HX-Request": "true"})
	if err != nil {
		return err
	}

	k := keyRe.FindString(page)
	if k == "" {
		return fmt.Errorf("no API key in the /admin/apikeys response")
	}

	fmt.Println(k)

	return nil
}

// Expectation sections in the dataset: "#@ blocked", "#@ suspicious", "#@ clean", "#@ lookalike" switch the section for the URLs below.
type expectation struct{ blocked, suspicious, clean, lookalike []string }

func parseExpectations(r io.Reader) (expectation, error) {
	var e expectation

	cur := ""
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())

		switch {
		case line == "":
		case strings.HasPrefix(line, "#@"):
			cur = strings.TrimSpace(strings.TrimPrefix(line, "#@"))
		case strings.HasPrefix(line, "#"):
		case cur == "blocked":
			e.blocked = append(e.blocked, line)
		case cur == "suspicious":
			e.suspicious = append(e.suspicious, line)
		case cur == "clean":
			e.clean = append(e.clean, line)
		case cur == "lookalike":
			e.lookalike = append(e.lookalike, line)
		}
	}

	return e, sc.Err()
}

type checkResult struct {
	Blacklisted     bool   `json:"blacklisted"`
	Whitelisted     bool   `json:"whitelisted"`
	LookalikeOf     string `json:"lookalike_of"`
	LookalikeReason string `json:"lookalike_reason"`
}

func checkURL(ctx context.Context, hc *http.Client, node, key, u string) (checkResult, error) {
	var res checkResult

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(node, "/")+"/v1/check?type=url&value="+url.QueryEscape(u), nil)
	if err != nil {
		return res, err
	}

	req.Header.Set("X-API-Key", key)

	resp, err := hc.Do(req)
	if err != nil {
		return res, redactKey(err, key)
	}
	defer resp.Body.Close()

	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return res, fmt.Errorf("check %q: HTTP %d: %s", u, resp.StatusCode, b)
	}

	return res, json.Unmarshal(b, &res)
}

// waitChecked polls /v1/check until ok(res) or the deadline (cross-server propagation takes a few ms to seconds).
func waitChecked(ctx context.Context, hc *http.Client, node, key, u string, within time.Duration, ok func(checkResult) bool) (checkResult, time.Duration, error) {
	start := time.Now()

	for {
		res, err := checkURL(ctx, hc, node, key, u)
		if err != nil {
			return res, time.Since(start), err
		}

		if ok(res) || time.Since(start) >= within {
			return res, time.Since(start), nil
		}

		select {
		case <-ctx.Done():
			return res, time.Since(start), ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

var (
	aiRowRe  = regexp.MustCompile(`<tr>\s*<td>\d+</td>`)
	nextRe   = regexp.MustCompile(`href="([^"]+)">Trang sau`)
	tagAdded = "AI đã thêm"
	tagSusp  = "AI nghi ngờ (chưa chặn)"
)

// countAINotifications walks /admin/ai?all=1 (all pages) and returns the number of rows and per-type counts.
func countAINotifications(a *admin) (rows, added, suspicious int, err error) {
	path := "/admin/ai?all=1"

	for range 1000 {
		code, page, err := a.do("GET", path, nil, nil)
		if err != nil || code != http.StatusOK {
			return 0, 0, 0, fmt.Errorf("GET %s: code %d err %v", path, code, err)
		}

		rows += len(aiRowRe.FindAllString(page, -1))
		added += strings.Count(page, tagAdded)
		suspicious += strings.Count(page, tagSusp)

		m := nextRe.FindStringSubmatch(page)
		if m == nil {
			return rows, added, suspicious, nil
		}

		path = html.UnescapeString(m[1])
	}

	return rows, added, suspicious, fmt.Errorf("too many pages")
}

// cmdVerify checks every URL of the dataset on another server and counts the /admin/ai notifications.
func cmdVerify(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	node := fs.String("check-node", "http://127.0.0.1:8080", "server to run /v1/check against (use a different one than the writer)")
	key := fs.String("key", os.Getenv("VSF_API_KEY"), "API key with scope check")
	in := fs.String("in", "cmd/ai-sim/testdata/urls.txt", "dataset with '#@ blocked|suspicious|clean|lookalike' sections")
	results := fs.String("results", "", "JSONL written by `ai-sim run -out` (to compute expected notification counts)")
	adminNode := fs.String("admin-node", "", "server whose /admin/ai page is counted (empty = skip)")
	email := fs.String("email", "admin@multi.test", "admin email")
	pass := fs.String("pass", "ChangeMe-12345", "admin password")
	within := fs.Duration("within", 15*time.Second, "how long a blocked URL may take to show up on the check node")

	if err := fs.Parse(args); err != nil {
		return err
	}

	f, err := os.Open(*in) // #nosec G304 -- dataset path is a flag of an operator-run tool
	if err != nil {
		return err
	}

	exp, err := parseExpectations(f)
	_ = f.Close()

	if err != nil {
		return err
	}

	hc := &http.Client{Timeout: 10 * time.Second}
	fails := 0
	fail := func(format string, a ...any) {
		fails++

		fmt.Printf("FAIL "+format+"\n", a...)
	}

	var worst time.Duration

	for _, u := range exp.blocked {
		res, d, err := waitChecked(ctx, hc, *node, *key, u, *within, func(r checkResult) bool { return r.Blacklisted })
		if err != nil {
			return err
		}

		worst = max(worst, d)

		if !res.Blacklisted {
			fail("blocked expected but not blacklisted after %s: %s", d.Round(time.Millisecond), u)
		}
	}

	for _, u := range append(append([]string{}, exp.clean...), exp.suspicious...) {
		res, err := checkURL(ctx, hc, *node, *key, u)
		if err != nil {
			return err
		}

		if res.Blacklisted {
			fail("clean URL is blocked: %s", u)
		}
	}

	for _, u := range exp.lookalike {
		res, err := checkURL(ctx, hc, *node, *key, u)
		if err != nil {
			return err
		}

		if res.LookalikeOf == "" {
			fail("lookalike_of empty (reason=%q): %s", res.LookalikeReason, u)
		}
	}

	fmt.Printf("check on %s: blocked=%d clean=%d lookalike=%d, slowest blocked URL became visible after %s\n",
		*node, len(exp.blocked), len(exp.clean), len(exp.lookalike), worst.Round(time.Millisecond))

	if *adminNode != "" && *results != "" {
		fails += verifyNotifications(*adminNode, *email, *pass, *results, fail)
	}

	if fails > 0 {
		return fmt.Errorf("%d expectation(s) failed", fails)
	}

	fmt.Println("OK: all expectations met")

	return nil
}

func verifyNotifications(node, email, pass, results string, fail func(string, ...any)) int {
	before := 0

	rf, err := os.Open(results) // #nosec G304 -- results path is a flag of an operator-run tool
	if err != nil {
		fail("open results: %v", err)

		return 1
	}
	defer rf.Close()

	wantCreated, wantSusp := 0, 0
	sc := bufio.NewScanner(rf)
	sc.Buffer(make([]byte, 64<<10), 1<<20)

	for sc.Scan() {
		var r Record
		if json.Unmarshal(sc.Bytes(), &r) != nil {
			continue
		}

		if r.Status == "created" {
			wantCreated++
		}

		if r.Verdict == vSuspicious && r.Status == "skipped" && strings.Contains(r.ServerNote, "needs_review") {
			wantSusp++
		}
	}

	a := newAdmin(node)
	if err := a.login(email, pass); err != nil {
		fail("%v", err)

		return 1
	}

	rows, added, susp, err := countAINotifications(a)
	if err != nil {
		fail("%v", err)

		return 1
	}

	fmt.Printf("/admin/ai on %s: rows=%d added=%d suspicious=%d (results file: created=%d needs_review=%d)\n", node, rows, added, susp, wantCreated, wantSusp)

	if added != wantCreated {
		fail("notifications 'AI đã thêm'=%d, results say created=%d", added, wantCreated)
		before++
	}

	if susp != wantSusp {
		fail("notifications 'AI nghi ngờ'=%d, results say needs_review=%d", susp, wantSusp)
		before++
	}

	return before
}
