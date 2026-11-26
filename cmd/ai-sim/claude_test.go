package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func claudeReply(text string) string {
	b, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": text}}})

	return string(b)
}

func TestClaudeClassifyOK(t *testing.T) {
	var gotKey, gotVer, gotBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotVer = r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")

		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		gotBody = b.String()

		fmt.Fprint(w, claudeReply("```json\n{\"verdict\":\"Phishing\",\"confidence\":0.93,\"reason\":\"brand impersonation\"}\n```"))
	}))
	defer srv.Close()

	c := &ClaudeClassifier{APIKey: "sk-ant-secret", Model: "claude-haiku-5-5", BaseURL: srv.URL}

	d, err := c.Classify(context.Background(), "https://vietcombank-xacminh.example/")
	if err != nil {
		t.Fatal(err)
	}

	if d.Verdict != vPhishing || d.Confidence != 0.93 || !strings.Contains(d.Reason, "brand impersonation") {
		t.Fatalf("decision = %+v", d)
	}

	if gotKey != "sk-ant-secret" || gotVer == "" || !strings.Contains(gotBody, `"model":"claude-haiku-5-5"`) || !strings.Contains(gotBody, "vietcombank-xacminh.example") {
		t.Fatalf("bad request: key=%q ver=%q body=%s", gotKey, gotVer, gotBody)
	}
}

func TestClaudeRetriesThenFailsWithoutLeakingKey(t *testing.T) {
	var n atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { n.Add(1); w.WriteHeader(529) }))
	defer srv.Close()

	c := &ClaudeClassifier{APIKey: "sk-ant-secret", Model: "m", BaseURL: srv.URL, MaxRetries: 2, sleep: func(time.Duration) {}}

	_, err := c.Classify(context.Background(), "a.test")
	if err == nil || strings.Contains(err.Error(), "sk-ant-secret") || n.Load() != 3 {
		t.Fatalf("err=%v attempts=%d", err, n.Load())
	}
}

func TestClaude4xxNotRetried(t *testing.T) {
	var n atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { n.Add(1); w.WriteHeader(401) }))
	defer srv.Close()

	c := &ClaudeClassifier{APIKey: "k", Model: "m", BaseURL: srv.URL, sleep: func(time.Duration) {}}
	if _, err := c.Classify(context.Background(), "a.test"); err == nil || n.Load() != 1 {
		t.Fatalf("err=%v attempts=%d", err, n.Load())
	}
}

func TestParseClaudeReplyRejectsBadOutput(t *testing.T) {
	for name, text := range map[string]string{
		"no json":       "I think it is bad",
		"unknown label": `{"verdict":"evil","confidence":0.9}`,
		"conf too big":  `{"verdict":"scam","confidence":1.5}`,
		"conf negative": `{"verdict":"scam","confidence":-1}`,
		"broken":        `{"verdict":"scam",`,
	} {
		if _, err := parseClaudeReply([]byte(claudeReply(text))); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

// TestRunClaudeFallsBackToHeuristic: Claude answers for one URL and fails for the other; the failed one is still sent.
func TestRunClaudeFallsBackToHeuristic(t *testing.T) {
	claude := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)

		if strings.Contains(b.String(), "ok-url") {
			fmt.Fprint(w, claudeReply(`{"verdict":"safe","confidence":0.9,"reason":"fine"}`))

			return
		}

		w.WriteHeader(400)
	}))
	defer claude.Close()

	vsf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"results":[{"index":0,"status":"skipped"},{"index":1,"status":"created"}],"summary":{}}`)
	}))
	defer vsf.Close()

	var out, logb bytes.Buffer

	cfg := config{mode: "claude", model: "claude-haiku-5-5", claudeKey: "sk-ant-secret", claudeURL: claude.URL, key: "k", baseURL: vsf.URL, batch: 10}

	sum, err := run(context.Background(), cfg, strings.NewReader("https://ok-url.example/\nhttps://khuyenmai-trungthuong-3.test/\n"), &out, &logb)
	if err != nil {
		t.Fatal(err)
	}

	if sum.Sources["claude"] != 1 || sum.Sources["fallback"] != 1 || sum.Verdicts[vScam] != 1 {
		t.Fatalf("summary = %+v", sum)
	}

	if strings.Contains(out.String()+logb.String(), "sk-ant-secret") {
		t.Fatal("API key leaked into output/log")
	}
}

func TestRunClaudeWithoutKeyUsesHeuristic(t *testing.T) {
	var out bytes.Buffer

	sum, err := run(context.Background(), config{mode: "claude", dryRun: true}, strings.NewReader("https://www.google.com/\n"), nil, &out)
	if err != nil || sum.Sources["heuristic"] != 1 || !strings.Contains(out.String(), "ANTHROPIC_API_KEY not set") {
		t.Fatalf("%+v %v %s", sum, err, out.String())
	}
}
