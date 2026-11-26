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
