package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	defaultClaudeModel = "claude-haiku-5-5"
	claudeEndpoint     = "https://api.anthropic.com"
)

// ClaudeClassifier asks the Claude Messages API for a verdict per URL. On a final failure the caller falls back to
// the heuristic.
type ClaudeClassifier struct {
	APIKey     string
	Model      string
	BaseURL    string
	HTTP       *http.Client
	MaxRetries int // extra attempts after the first (default 2)
	sleep      func(time.Duration)
}

// Name implements Classifier.
func (c *ClaudeClassifier) Name() string { return "claude" }

// ModelName implements Classifier.
func (c *ClaudeClassifier) ModelName() string { return c.Model }

// Classify returns a validated verdict or an error (never contains the API key).
func (c *ClaudeClassifier) Classify(ctx context.Context, rawURL string) (Decision, error) {
	reqBody, _ := json.Marshal(map[string]any{
		"model":      c.Model,
		"max_tokens": 300,
		"system":     classifierSystem,
		"messages":   []map[string]string{{"role": "user", "content": userPrompt(rawURL)}},
	})

	base := c.BaseURL
	if base == "" {
		base = claudeEndpoint
	}

	b, err := postWithRetry(ctx, llmCall{
		name:     c.Name(),
		endpoint: strings.TrimRight(base, "/") + "/v1/messages",
		key:      c.APIKey,
		headers: map[string]string{
			"content-type":      "application/json",
			"x-api-key":         c.APIKey,
			"anthropic-version": "2023-06-01",
		},
		body:       reqBody,
		http:       c.HTTP,
		maxRetries: c.MaxRetries,
		sleep:      c.sleep,
	})
	if err != nil {
		return Decision{}, err
	}

	return parseClaudeReply(b)
}

// parseClaudeReply extracts and validates the JSON verdict from a Messages API response body.
func parseClaudeReply(body []byte) (Decision, error) {
	var env struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}

	if err := json.Unmarshal(body, &env); err != nil {
		return Decision{}, fmt.Errorf("claude: bad envelope: %w", err)
	}

	var text string

	for _, c := range env.Content {
		if c.Type == "text" {
			text += c.Text
		}
	}

	return parseVerdict("claude", text)
}
