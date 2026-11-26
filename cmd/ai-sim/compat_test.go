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

func chatReply(text string) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": text}}}})

	return string(b)
}

func TestChatClassifyOK(t *testing.T) {
	var gotPath, gotAuth, gotBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")

		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		gotBody = b.String()

		fmt.Fprint(w, chatReply("```json\n{\"verdict\":\"Phishing\",\"confidence\":0.91,\"reason\":\"fake bank\"}\n```"))
	}))
	defer srv.Close()

	c := &ChatClassifier{Vendor: "gemini", APIKey: "secret-key", Model: "gemini-test", BaseURL: srv.URL + "/v1beta/openai/"}

	d, err := c.Classify(context.Background(), "https://vietcombank-xacminh.example/")
	if err != nil {
		t.Fatal(err)
	}

	if d.Verdict != vPhishing || d.Confidence != 0.91 || d.Reason != "gemini: fake bank" {
		t.Fatalf("decision = %+v", d)
	}

	if gotPath != "/v1beta/openai/chat/completions" || gotAuth != "Bearer secret-key" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}

	// Portability: only the fields every vendor accepts.
	var req map[string]any
	if err := json.Unmarshal([]byte(gotBody), &req); err != nil {
		t.Fatal(err)
	}

	if len(req) != 2 || req["model"] != "gemini-test" || !strings.Contains(gotBody, "vietcombank-xacminh.example") {
		t.Fatalf("body = %s", gotBody)
	}
}

func TestChatNoKeySendsNoAuthorization(t *testing.T) {
	var hasAuth atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hasAuth.Store(r.Header.Get("Authorization") != "")
		fmt.Fprint(w, chatReply(`<think>maybe {not json}</think>{"verdict":"safe","confidence":0.8,"reason":"ok"}`))
	}))
	defer srv.Close()

	c := &ChatClassifier{Vendor: "ollama", Model: "m", BaseURL: srv.URL}

	d, err := c.Classify(context.Background(), "a.test")
	if err != nil || d.Verdict != vSafe || hasAuth.Load() {
		t.Fatalf("d=%+v err=%v auth=%v", d, err, hasAuth.Load())
	}
}

func TestChatRetriesAndDoesNotLeakKey(t *testing.T) {
	for status, attempts := range map[int]int32{429: 3, 503: 3, 400: 1, 401: 1, 404: 1} {
		var n atomic.Int32

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { n.Add(1); w.WriteHeader(status) }))

		c := &ChatClassifier{Vendor: "openai", APIKey: "secret-key", Model: "m", BaseURL: srv.URL, sleep: func(time.Duration) {}}

		_, err := c.Classify(context.Background(), "a.test")
		if err == nil || strings.Contains(err.Error(), "secret-key") || n.Load() != attempts {
			t.Errorf("HTTP %d: err=%v attempts=%d want %d", status, err, n.Load(), attempts)
		}

		srv.Close()
	}
}

// A redirect must not replay the request (and its key) against another server.
func TestAIRedirectIsNotFollowed(t *testing.T) {
	var reached atomic.Bool

	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Store(true) }))
	defer other.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()

	for _, c := range []Classifier{
		&ChatClassifier{Vendor: "compat", APIKey: "k", Model: "m", BaseURL: srv.URL},
		&ClaudeClassifier{APIKey: "k", Model: "m", BaseURL: srv.URL},
	} {
		if _, err := c.Classify(context.Background(), "a.test"); err == nil {
			t.Errorf("%s: want error on redirect", c.Name())
		}
	}

	if reached.Load() {
		t.Fatal("the redirect was followed")
	}
}

func TestParseChatReplyRejectsBadOutput(t *testing.T) {
	for name, body := range map[string]string{
		"not json":      "<html>",
		"no choices":    `{"choices":[]}`,
		"empty content": chatReply(""),
		"unknown label": chatReply(`{"verdict":"evil","confidence":0.9}`),
		"conf too big":  chatReply(`{"verdict":"scam","confidence":7}`),
		"only thinking": chatReply(`<think>{"verdict":"scam","confidence":0.9}</think>`),
	} {
		if _, err := parseChatReply("x", []byte(body)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestNewClassifierPresets(t *testing.T) {
	cases := []struct {
		cfg         config
		base, model string
	}{
		{config{mode: "gemini", aiKey: "k"}, "https://generativelanguage.googleapis.com/v1beta/openai", "gemini-3.5-flash-lite"},
		{config{mode: "gemini", aiKey: "k", model: "other"}, "https://generativelanguage.googleapis.com/v1beta/openai", "other"},
		{config{mode: "openai", aiKey: "k", model: "m"}, "https://api.openai.com/v1", "m"},
		{config{mode: "ollama", model: "llama"}, "http://127.0.0.1:11434/v1", "llama"},
		{config{mode: "ollama", model: "llama", aiURL: "http://gpu-box:11434/v1"}, "http://gpu-box:11434/v1", "llama"},
		{config{mode: "compat", model: "m", aiKey: "k", aiURL: "https://host.example/v1"}, "https://host.example/v1", "m"},
		{config{mode: "compat", model: "m", aiKey: "k", aiURL: "http://localhost:9/v1"}, "http://localhost:9/v1", "m"},
	}

	for _, tc := range cases {
		cl, err := newClassifier(tc.cfg, &bytes.Buffer{})

		c, ok := cl.(*ChatClassifier)
		if err != nil || !ok || c.BaseURL != tc.base || c.ModelName() != tc.model || c.Name() != tc.cfg.mode {
			t.Errorf("%+v -> %+v, %v", tc.cfg, cl, err)
		}
	}

	cl, err := newClassifier(config{mode: "claude", claudeKey: "k"}, &bytes.Buffer{})
	if err != nil || cl.ModelName() != defaultClaudeModel {
		t.Errorf("claude default: %+v, %v", cl, err)
	}
}

func TestNewClassifierRejectsBadSettings(t *testing.T) {
	for name, cfg := range map[string]config{
		"unknown mode":                 {mode: "grok"},
		"openai without model":         {mode: "openai", aiKey: "k"},
		"ollama without model":         {mode: "ollama"},
		"compat without url":           {mode: "compat", model: "m"},
		"hosted key sent elsewhere":    {mode: "gemini", aiKey: "k", aiURL: "https://evil.example/v1"},
		"claude with ai-url":           {mode: "claude", claudeKey: "k", aiURL: "https://evil.example/v1"},
		"key over plain http":          {mode: "compat", model: "m", aiKey: "k", aiURL: "http://host.example/v1"},
		"key over plain http to a LAN": {mode: "compat", model: "m", aiKey: "k", aiURL: "http://192.168.1.10/v1"},
		"loopback lookalike over http": {mode: "compat", model: "m", aiKey: "k", aiURL: "http://127.0.0.1.evil.example/v1"},
		"not http":                     {mode: "compat", model: "m", aiURL: "ftp://host/v1"},
		"no scheme":                    {mode: "compat", model: "m", aiURL: "host.example/v1"},
	} {
		if cl, err := newClassifier(cfg, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: want error, got %+v", name, cl)
		}
	}
}

func TestReadURLsStripsBOM(t *testing.T) {
	bom := byteOrderMark
	got, err := readURLs(strings.NewReader(bom + "https://a.example/\r\n" + bom + "# comment\nhttps://b.example/\n" + bom + "\n"))
	if err != nil || len(got) != 2 || got[0] != "https://a.example/" || got[1] != "https://b.example/" {
		t.Fatalf("%q %v", got, err)
	}
}

func TestRunHostedVendorWithoutKeyUsesHeuristic(t *testing.T) {
	for mode, env := range map[string]string{"gemini": "GEMINI_API_KEY", "openai": "OPENAI_API_KEY"} {
		var logb bytes.Buffer

		sum, err := run(context.Background(), config{mode: mode, model: "m", dryRun: true}, strings.NewReader("https://www.google.com/\n"), nil, &logb)
		if err != nil || sum.Sources["heuristic"] != 1 || !strings.Contains(logb.String(), env+" not set") {
			t.Errorf("%s: %+v %v %s", mode, sum, err, logb.String())
		}
	}
}

// Whole path with a fake vendor and a fake VSF server: answered URLs carry the vendor as source, failed ones fall back,
// and the key appears nowhere. Run with -race: every URL fails or succeeds on a different worker.
func TestRunCompatEndToEnd(t *testing.T) {
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)

		if strings.Contains(b.String(), "good") {
			fmt.Fprint(w, chatReply(`{"verdict":"scam","confidence":0.77,"reason":"fake prize"}`))

			return
		}

		w.WriteHeader(400)
	}))
	defer ai.Close()

	var sent atomic.Value

	vsf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		sent.Store(b.String())
		fmt.Fprint(w, `{"results":[`+
			`{"index":0,"status":"created"},{"index":1,"status":"skipped"},{"index":2,"status":"skipped"},`+
			`{"index":3,"status":"skipped"},{"index":4,"status":"skipped"},{"index":5,"status":"skipped"}],"summary":{}}`)
	}))
	defer vsf.Close()

	var out, logb bytes.Buffer

	cfg := config{mode: "compat", model: "my-model", aiKey: "secret-key", aiURL: ai.URL, key: "k", baseURL: vsf.URL, batch: 10}
	urls := "https://good.example/\nhttps://b1.example/\nhttps://b2.example/\nhttps://b3.example/\nhttps://b4.example/\nhttps://b5.example/\n"

	sum, err := run(context.Background(), cfg, strings.NewReader(urls), &out, &logb)
	if err != nil {
		t.Fatal(err)
	}

	if sum.Sources["compat"] != 1 || sum.Sources["fallback"] != 5 || sum.Statuses["created"] != 1 {
		t.Fatalf("summary = %+v", sum)
	}

	body, _ := sent.Load().(string)
	if !strings.Contains(body, `"model":"my-model"`) || !strings.Contains(body, "compat: fake prize") {
		t.Fatalf("sent to VSF: %s", body)
	}

	if !strings.Contains(logb.String(), "compat fallbacks to heuristic: 5 of 6") {
		t.Fatalf("log = %s", logb.String())
	}

	if strings.Contains(out.String()+logb.String()+body, "secret-key") {
		t.Fatal("API key leaked")
	}
}
