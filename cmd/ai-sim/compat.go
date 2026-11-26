package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// provider is one vendor that speaks the OpenAI "chat completions" format. Adding a vendor = adding one row here.
type provider struct {
	baseURL      string // the request goes to baseURL + "/chat/completions"
	keyEnv       string // environment variable holding the API key ("" = the vendor needs none)
	keyRequired  bool   // without a key every URL falls back to the heuristic
	defaultModel string // "" = -model is mandatory
	allowAIURL   bool   // -ai-url may override baseURL (never for a hosted vendor: its key must not go elsewhere)
	timeout      time.Duration
}

var providers = map[string]provider{
	"gemini": {
		baseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		keyEnv:  "GEMINI_API_KEY", keyRequired: true, defaultModel: "gemini-3.5-flash-lite", timeout: 30 * time.Second,
	},
	"openai": {baseURL: "https://api.openai.com/v1", keyEnv: "OPENAI_API_KEY", keyRequired: true, timeout: 30 * time.Second},
	// Local models can need a long first load on a laptop, hence the longer timeout.
	"ollama": {baseURL: "http://127.0.0.1:11434/v1", allowAIURL: true, timeout: 2 * time.Minute},
	"compat": {keyEnv: "AI_API_KEY", allowAIURL: true, timeout: 2 * time.Minute},
}

const modeList = "heuristic | claude | gemini | openai | ollama | compat"

// newClassifier validates the AI settings and builds the classifier of -mode. It returns (nil, nil) when every URL
// should be scored by the heuristic: -mode heuristic, or a hosted vendor whose key is not set (with a warning).
func newClassifier(c config, logw io.Writer) (Classifier, error) {
	if c.mode == "heuristic" {
		return nil, nil
	}

	if c.mode == "claude" {
		if c.aiURL != "" {
			return nil, errors.New("-ai-url only applies to -mode ollama or compat")
		}

		if c.claudeKey == "" {
			fmt.Fprintln(logw, "ANTHROPIC_API_KEY not set: -mode claude falls back to heuristic for every URL")

			return nil, nil
		}

		model := c.model
		if model == "" {
			model = defaultClaudeModel
		}

		return &ClaudeClassifier{APIKey: c.claudeKey, Model: model, BaseURL: c.claudeURL}, nil
	}

	p, ok := providers[c.mode]
	if !ok {
		return nil, fmt.Errorf("unknown -mode %q (%s)", c.mode, modeList)
	}

	if c.aiURL != "" && !p.allowAIURL {
		return nil, errors.New("-ai-url only applies to -mode ollama or compat")
	}

	base := p.baseURL
	if c.aiURL != "" {
		base = c.aiURL
	}

	if base == "" {
		return nil, fmt.Errorf("-mode %s needs -ai-url (for example https://host/v1)", c.mode)
	}

	model := c.model
	if model == "" {
		model = p.defaultModel
	}

	if model == "" {
		return nil, fmt.Errorf("-mode %s needs -model", c.mode)
	}

	if p.keyRequired && c.aiKey == "" {
		fmt.Fprintf(logw, "%s not set: -mode %s falls back to heuristic for every URL\n", p.keyEnv, c.mode)

		return nil, nil
	}

	if err := checkAIURL(base, c.aiKey); err != nil {
		return nil, err
	}

	return &ChatClassifier{Vendor: c.mode, APIKey: c.aiKey, Model: model, BaseURL: base, Timeout: p.timeout}, nil
}

// checkAIURL rejects malformed base URLs and refuses to send a key in clear text to anything but this machine.
// The error never echoes the URL: it may carry credentials.
func checkAIURL(raw, key string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("invalid AI base URL: want http(s)://host/...")
	}

	if u.Scheme == "http" && key != "" {
		host := u.Hostname()
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return fmt.Errorf("refusing to send the API key over plain http to %s: use https", host)
		}
	}

	return nil
}

// ChatClassifier asks any OpenAI-compatible chat completions API for a verdict per URL.
type ChatClassifier struct {
	Vendor     string
	APIKey     string // empty = no Authorization header (local models)
	Model      string
	BaseURL    string
	Timeout    time.Duration
	HTTP       *http.Client
	MaxRetries int // extra attempts after the first (default 2)
	sleep      func(time.Duration)
}

// Name implements Classifier.
func (c *ChatClassifier) Name() string { return c.Vendor }

// ModelName implements Classifier.
func (c *ChatClassifier) ModelName() string { return c.Model }

// Classify returns a validated verdict or an error (never contains the API key).
func (c *ChatClassifier) Classify(ctx context.Context, rawURL string) (Decision, error) {
	// Only the two fields every vendor accepts: max_tokens, temperature and response_format are rejected or
	// interpreted differently by some of them. The answer is validated by parseVerdict instead.
	reqBody, _ := json.Marshal(map[string]any{
		"model": c.Model,
		"messages": []map[string]string{
			{"role": "system", "content": classifierSystem},
			{"role": "user", "content": userPrompt(rawURL)},
		},
	})

	headers := map[string]string{"content-type": "application/json"}
	if c.APIKey != "" {
		headers["authorization"] = "Bearer " + c.APIKey
	}

	b, err := postWithRetry(ctx, llmCall{
		name:       c.Vendor,
		endpoint:   strings.TrimRight(c.BaseURL, "/") + "/chat/completions",
		key:        c.APIKey,
		headers:    headers,
		body:       reqBody,
		http:       c.HTTP,
		timeout:    c.Timeout,
		maxRetries: c.MaxRetries,
		sleep:      c.sleep,
	})
	if err != nil {
		return Decision{}, err
	}

	return parseChatReply(c.Vendor, b)
}

// parseChatReply extracts and validates the JSON verdict from a chat completions response body.
func parseChatReply(name string, body []byte) (Decision, error) {
	var env struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}

	if err := json.Unmarshal(body, &env); err != nil {
		return Decision{}, fmt.Errorf("%s: bad envelope: %w", name, err)
	}

	if len(env.Choices) == 0 {
		return Decision{}, fmt.Errorf("%s: reply has no choices", name)
	}

	text := env.Choices[0].Message.Content

	// Reasoning models served locally put their thinking (which may contain braces) before the answer.
	if i := strings.LastIndex(text, "</think>"); i >= 0 {
		text = text[i+len("</think>"):]
	}

	return parseVerdict(name, text)
}
