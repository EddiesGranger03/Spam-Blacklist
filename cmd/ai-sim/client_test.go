package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fastClient(url string) *Client {
	return &Client{BaseURL: url, Key: "vsf_testkey", sleep: func(context.Context, time.Duration) error { return nil }}
}

func okBody(n int) string {
	var res []string
	for i := range n {
		res = append(res, fmt.Sprintf(`{"index":%d,"status":"created","entry_id":%d,"match_type":"domain","value":"h%d.test"}`, i, i+1, i))
	}

	return `{"results":[` + strings.Join(res, ",") + `],"summary":{"created":` + fmt.Sprint(n) + `}}`
}

func TestClientSendHeadersAndBody(t *testing.T) {
	var gotKey, gotPath, gotCT string

	var got struct{ Items []Item }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotPath, gotCT = r.Header.Get("X-API-Key"), r.URL.Path, r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&got)
		fmt.Fprint(w, okBody(2))
	}))
	defer srv.Close()

	resp, err := fastClient(srv.URL).Send(context.Background(), []Item{{URL: "a.test", Verdict: vScam, Confidence: 0.9}, {URL: "b.test", Verdict: vSafe, Confidence: 0.8}})
	if err != nil {
		t.Fatal(err)
	}

	if gotKey != "vsf_testkey" || gotPath != "/v1/ai/verdicts" || gotCT != "application/json" || len(got.Items) != 2 || got.Items[0].URL != "a.test" {
		t.Fatalf("bad request: key=%q path=%q ct=%q items=%v", gotKey, gotPath, gotCT, got.Items)
	}

	if len(resp.Results) != 2 || resp.Summary["created"] != 2 {
		t.Fatalf("bad response: %+v", resp)
	}
}

func TestClientRetries429And503ThenSucceeds(t *testing.T) {
	var n atomic.Int32

	var slept []time.Duration

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch n.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			fmt.Fprint(w, okBody(1))
		}
	}))
	defer srv.Close()

	c := fastClient(srv.URL)
	c.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }

	if _, err := c.Send(context.Background(), []Item{{URL: "a.test", Verdict: vScam, Confidence: 0.9}}); err != nil {
		t.Fatal(err)
	}

	if n.Load() != 3 {
		t.Fatalf("attempts = %d, want 3", n.Load())
	}

	if len(slept) != 2 || slept[0] != 2*time.Second {
		t.Fatalf("Retry-After not honoured: %v", slept)
	}
}

func TestClientDoesNotRetryClientErrors(t *testing.T) {
	for _, code := range []int{400, 401, 403, 413} {
		var n atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n.Add(1)
			w.WriteHeader(code)
			fmt.Fprint(w, `{"error":"nope"}`)
		}))

		_, err := fastClient(srv.URL).Send(context.Background(), []Item{{URL: "a.test", Verdict: vScam, Confidence: 1}})
		srv.Close()

		var he *HTTPError
		if !errors.As(err, &he) || he.Code != code || n.Load() != 1 {
			t.Fatalf("code %d: err=%v attempts=%d", code, err, n.Load())
		}
	}
}

func TestClientGivesUpAndNeverLeaksKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))

	c := fastClient(srv.URL)
	c.MaxRetries = 2

	_, err := c.Send(context.Background(), []Item{{URL: "a.test", Verdict: vScam, Confidence: 1}})
	if err == nil || !strings.Contains(err.Error(), "giving up after 3 attempts") {
		t.Fatalf("err = %v", err)
	}

	srv.Close() // connection refused now; the key must not appear in the error either

	_, err = c.Send(context.Background(), []Item{{URL: "a.test", Verdict: vScam, Confidence: 1}})
	if err == nil || strings.Contains(err.Error(), "vsf_testkey") {
		t.Fatalf("err = %v", err)
	}
}

func TestClientPaceSpreadsBatches(t *testing.T) {
	c := &Client{RPS: 100}

	var total time.Duration

	c.sleep = func(_ context.Context, d time.Duration) error { total += d; return nil }

	// 3 batches of 50 items at 100 items/s: the 2nd and 3rd wait ~0.5 s and ~1 s from the first.
	for range 3 {
		if err := c.pace(context.Background(), 50); err != nil {
			t.Fatal(err)
		}
	}

	if total < 1400*time.Millisecond || total > 1600*time.Millisecond {
		t.Fatalf("total wait = %v, want ~1.5s (0+0.5+1.0)", total)
	}
}

func TestRunEndToEndWithFakeServer(t *testing.T) {
	var batches []int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Items []Item }
		_ = json.NewDecoder(r.Body).Decode(&req)
		batches = append(batches, len(req.Items))

		var res []string

		for i, it := range req.Items {
			st := "created"

			switch {
			case it.Verdict == vSafe, it.Verdict == vSuspicious:
				st = "skipped"
			case strings.Contains(it.URL, "bad"):
				st = "invalid"
			}

			res = append(res, fmt.Sprintf(`{"index":%d,"status":%q,"match_type":"domain","value":"x"}`, i, st))
		}

		fmt.Fprint(w, `{"results":[`+strings.Join(res, ",")+`],"summary":{}}`)
	}))
	defer srv.Close()

	in := "# comment\n\nhttps://www.google.com/\nhttps://khuyenmai-trungthuong-1.test/\nhttps://cdn.example/a/evil.exe\nbad-but-scored.test\nhttps://khuyenmai-trungthuong-2.test/\n"

	var out, logb bytes.Buffer

	sum, err := run(context.Background(), config{mode: "heuristic", batch: 2, key: "k", baseURL: srv.URL, rps: 0}, strings.NewReader(in), &out, &logb)
	if err != nil {
		t.Fatal(err)
	}

	if fmt.Sprint(batches) != "[2 2 1]" {
		t.Fatalf("batches = %v", batches)
	}

	// google (safe) -> skipped; 3 malicious -> created; "bad-but-scored.test" scores safe -> skipped.
	if sum.Total != 5 || sum.Statuses["created"] != 3 || sum.Statuses["skipped"] != 2 {
		t.Fatalf("summary = %+v", sum)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("jsonl lines = %d", len(lines))
	}

	var r Record
	if err := json.Unmarshal([]byte(lines[2]), &r); err != nil || r.Verdict != vMalware || r.Status != "created" || r.Source != "heuristic" || !strings.HasPrefix(r.ExternalID, "sim-") {
		t.Fatalf("record = %+v err=%v", r, err)
	}
}

func TestRunDryRunAndErrors(t *testing.T) {
	var out bytes.Buffer

	sum, err := run(context.Background(), config{mode: "heuristic", dryRun: true}, strings.NewReader("https://www.google.com/\n"), &out, &out)
	if err != nil || sum.Verdicts[vSafe] != 1 {
		t.Fatalf("dry run: %+v %v", sum, err)
	}

	if _, err := run(context.Background(), config{mode: "heuristic"}, strings.NewReader("a.test\n"), nil, &out); err == nil {
		t.Fatal("missing key must fail")
	}

	if _, err := run(context.Background(), config{mode: "nope", dryRun: true}, strings.NewReader("a.test\n"), nil, &out); err == nil {
		t.Fatal("bad mode must fail")
	}

	if _, err := run(context.Background(), config{mode: "heuristic", dryRun: true}, strings.NewReader("# only comments\n"), nil, &out); err == nil {
		t.Fatal("empty input must fail")
	}
}

func TestRunStopsOn403(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }))
	defer srv.Close()

	var out bytes.Buffer

	_, err := run(context.Background(), config{mode: "heuristic", key: "k", baseURL: srv.URL, batch: 10}, strings.NewReader("a.test\n"), &out, &out)

	var he *HTTPError
	if !errors.As(err, &he) || he.Code != 403 {
		t.Fatalf("err = %v", err)
	}

	if !strings.Contains(out.String(), `"url":"a.test"`) {
		t.Fatalf("records must still be written on failure: %s", out.String())
	}
}

func TestExternalIDStableAndDistinct(t *testing.T) {
	a, b := externalID("", "m", "x.test"), externalID("", "m", "x.test")
	if a != b || a == externalID("r2", "m", "x.test") || a == externalID("", "m", "y.test") || len(a) > 128 {
		t.Fatalf("external id: %s", a)
	}
}

// admin.login: 303 sau POST rồi đọc CSRF token từ /admin/entries; các nhánh lỗi báo rõ.
func TestAdminLogin(t *testing.T) {
	var loginCode atomic.Int32
	loginCode.Store(http.StatusSeeOther)

	csrfPage := `<body hx-headers='{"X-CSRF-Token":"tok-abc"}'>`
	var page atomic.Value
	page.Store(csrfPage)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/admin/login":
			if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.PostFormValue("email") != "a@b.test" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}

			http.SetCookie(w, &http.Cookie{Name: "vsf_session", Value: "s1", Path: "/"})
			w.Header().Set("Location", "/admin/entries")
			w.WriteHeader(int(loginCode.Load()))
		case r.URL.Path == "/admin/entries":
			if c, err := r.Cookie("vsf_session"); err != nil || c.Value != "s1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}

			_, _ = w.Write([]byte(page.Load().(string)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	a := newAdmin(srv.URL + "/")
	if err := a.login("a@b.test", "pw"); err != nil || a.csrf != "tok-abc" {
		t.Fatalf("login: err=%v csrf=%q", err, a.csrf)
	}

	page.Store("<body>no token</body>")

	if err := newAdmin(srv.URL).login("a@b.test", "pw"); err == nil || !strings.Contains(err.Error(), "CSRF") {
		t.Errorf("missing CSRF token: %v", err)
	}

	loginCode.Store(http.StatusOK) // sai mật khẩu: trang login vẽ lại với 200

	if err := newAdmin(srv.URL).login("a@b.test", "pw"); err == nil || !strings.Contains(err.Error(), "login failed") {
		t.Errorf("wrong password: %v", err)
	}

	srv.Close()

	if err := newAdmin(srv.URL).login("a@b.test", "pw"); err == nil {
		t.Error("server down must be an error")
	}
}

func TestCheckURLAndWaitChecked(t *testing.T) {
	var calls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "vsf_k" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Query().Get("value") {
		case "https://bad.test/":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"x"}`))
		case "https://junk.test/":
			_, _ = w.Write([]byte(`not json`))
		default:
			// Lần thứ 3 trở đi mới thấy bị chặn (mô phỏng lan truyền giữa các server).
			_, _ = fmt.Fprintf(w, `{"blacklisted":%v}`, calls.Add(1) >= 3)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	hc := srv.Client()

	if res, err := checkURL(ctx, hc, srv.URL+"/", "vsf_k", "https://slow.test/"); err != nil || res.Blacklisted {
		t.Fatalf("first check: %+v %v", res, err)
	}

	if _, err := checkURL(ctx, hc, srv.URL, "vsf_k", "https://bad.test/"); err == nil || !strings.Contains(err.Error(), "HTTP 400") {
		t.Errorf("non-200: %v", err)
	}

	if _, err := checkURL(ctx, hc, srv.URL, "vsf_k", "https://junk.test/"); err == nil {
		t.Error("invalid JSON must be an error")
	}

	if _, err := checkURL(ctx, hc, srv.URL, "wrong", "https://x.test/"); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Errorf("bad key: %v", err)
	}

	res, _, err := waitChecked(ctx, hc, srv.URL, "vsf_k", "https://slow.test/", 5*time.Second, func(r checkResult) bool { return r.Blacklisted })
	if err != nil || !res.Blacklisted {
		t.Fatalf("waitChecked: %+v %v", res, err)
	}

	// Hết hạn chờ thì trả kết quả cuối, không lỗi.
	res, _, err = waitChecked(ctx, hc, srv.URL, "vsf_k", "https://slow.test/", 0, func(checkResult) bool { return false })
	if err != nil {
		t.Fatalf("waitChecked timeout: %+v %v", res, err)
	}

	cctx, cancel := context.WithCancel(ctx)
	cancel()

	if _, _, err := waitChecked(cctx, hc, srv.URL, "vsf_k", "https://slow.test/", time.Hour, func(checkResult) bool { return false }); err == nil {
		t.Error("canceled ctx must stop waitChecked")
	}
}

// Lỗi mạng chứa URL có key thì key phải được che.
func TestCheckURLNetworkErrorRedactsKey(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	key := "vsf_aaaaaaaa_" + strings.Repeat("b", 32)
	_, err := checkURL(context.Background(), http.DefaultClient, srv.URL, key, "https://"+key+".test/")

	if err == nil || strings.Contains(err.Error(), key) {
		t.Fatalf("err = %v (must be non-nil and without the key)", err)
	}

	if redactKey(errors.New("x"), "").Error() != "x" {
		t.Error("empty key must leave the error unchanged")
	}
}

func TestCountAINotificationsPaginates(t *testing.T) {
	pages := map[string]string{
		"/admin/ai": `<tr><td>1</td>AI đã thêm</tr><tr> <td>2</td>AI nghi ngờ (chưa chặn)</tr><a href="/admin/ai?all=1&amp;page=2">Trang sau</a>`,
		"2":         `<tr><td>3</td>AI đã thêm</tr>`,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") != "1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write([]byte(pages["2"]))
			return
		}

		_, _ = w.Write([]byte(pages["/admin/ai"]))
	}))
	defer srv.Close()

	rows, added, susp, err := countAINotifications(newAdmin(srv.URL))
	if err != nil || rows != 3 || added != 2 || susp != 1 {
		t.Fatalf("rows=%d added=%d susp=%d err=%v", rows, added, susp, err)
	}

	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })

	if _, _, _, err := countAINotifications(newAdmin(srv.URL)); err == nil {
		t.Error("403 must be an error")
	}
}

func TestSummaryFormatting(t *testing.T) {
	if got := kv(map[string]int{"b": 2, "a": 1}); got != "a=1 b=2" {
		t.Errorf("kv = %q (must be sorted)", got)
	}

	if kv(nil) != "" || sumMap(nil) != 0 || sumMap(map[string]int{"x": 2, "y": 3}) != 5 {
		t.Error("kv/sumMap on empty")
	}

	var buf bytes.Buffer

	printSummary(&buf, Summary{})
	if buf.Len() != 0 {
		t.Errorf("summary without statuses must print nothing: %q", buf.String())
	}

	printSummary(&buf, Summary{Total: 3, Statuses: map[string]int{"created": 2, "invalid": 1}, Verdicts: map[string]int{"scam": 3}})
	if s := buf.String(); !strings.Contains(s, "total=3 created=2") || !strings.Contains(s, "invalid=1") || !strings.Contains(s, "verdicts: scam=3") {
		t.Errorf("summary = %q", s)
	}

	buf.Reset()
	printKafkaSummary(&buf, kafkaSummary{Requests: 4, Sent: 3, Statuses: map[string]int{"created": 2, "skipped": 1}})

	if s := buf.String(); !strings.Contains(s, "requests_received=4 verdicts_sent=3 results_received=3") {
		t.Errorf("kafka summary = %q", s)
	}
}

func TestVerdictMsg(t *testing.T) {
	m := verdictMsg(kafkaVerdictMsg{URL: "https://a.test/", Verdict: "scam", Confidence: 0.9})
	if string(m.Key) != "https://a.test/" {
		t.Errorf("key = %q (partition key must be the URL)", m.Key)
	}

	var back map[string]any
	if err := json.Unmarshal(m.Value, &back); err != nil || back["verdict"] != "scam" || back["confidence"] != 0.9 {
		t.Errorf("value = %s err %v", m.Value, err)
	}

	if _, ok := back["reason"]; ok {
		t.Error("empty optional fields must be omitted")
	}
}
