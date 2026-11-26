package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Item is one entry of the POST /v1/ai/verdicts request body (unknown fields are rejected by the server).
type Item struct {
	URL        string  `json:"url"`
	MatchType  string  `json:"match_type,omitempty"`
	Verdict    string  `json:"verdict"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason,omitempty"`
	Model      string  `json:"model,omitempty"`
	ExternalID string  `json:"external_id,omitempty"`
}

// ItemResult mirrors one element of the response "results".
type ItemResult struct {
	Index      int    `json:"index"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	EntryID    int64  `json:"entry_id,omitempty"`
	MatchType  string `json:"match_type,omitempty"`
	Value      string `json:"value,omitempty"`
	ExternalID string `json:"external_id,omitempty"`
}

// BatchResponse is the 200 body of POST /v1/ai/verdicts.
type BatchResponse struct {
	Results []ItemResult   `json:"results"`
	Summary map[string]int `json:"summary"`
}

// HTTPError is a whole-batch failure (400/401/403/413/...).
type HTTPError struct {
	Code int
	Body string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Code, e.Body) }

// Client sends batches to the VSF server. Safe for sequential use; pacing state is not goroutine-safe.
type Client struct {
	BaseURL    string
	Key        string
	HTTP       *http.Client
	MaxRetries int           // extra attempts after the first for 429/5xx/network errors (default 4)
	RPS        float64       // items per second; 0 = unlimited
	MaxWait    time.Duration // cap for one backoff / Retry-After sleep (default 30s)

	next  time.Time
	sleep func(context.Context, time.Duration) error
}

func (c *Client) wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}

	if c.sleep != nil {
		return c.sleep(ctx, d)
	}

	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// pace reserves n items of the RPS budget: each batch of n items occupies n/RPS seconds of the timeline.
func (c *Client) pace(ctx context.Context, n int) error {
	if c.RPS <= 0 {
		return nil
	}

	now := time.Now()
	if c.next.Before(now) {
		c.next = now
	}

	delay := c.next.Sub(now)
	c.next = c.next.Add(time.Duration(float64(n) / c.RPS * float64(time.Second)))

	return c.wait(ctx, delay)
}

// Send posts one batch, retrying 429 (honouring Retry-After), 5xx and network errors with capped exponential backoff.
// Retrying is safe: the endpoint is idempotent. 400/401/403/413 are returned at once as *HTTPError.
func (c *Client) Send(ctx context.Context, items []Item) (*BatchResponse, error) {
	body, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		return nil, err
	}

	if err := c.pace(ctx, len(items)); err != nil {
		return nil, err
	}

	retries := c.MaxRetries
	if retries == 0 {
		retries = 4
	}

	maxWait := c.MaxWait
	if maxWait == 0 {
		maxWait = 30 * time.Second
	}

	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}

	var last error

	for attempt := 0; attempt <= retries; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/v1/ai/verdicts", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-API-Key", c.Key)

		backoff := min(maxWait, time.Duration(200<<attempt)*time.Millisecond)

		resp, err := hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}

			last = redactKey(err, c.Key)
		} else {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
			_ = resp.Body.Close()

			switch {
			case resp.StatusCode == http.StatusOK:
				var out BatchResponse
				if err := json.Unmarshal(b, &out); err != nil {
					return nil, fmt.Errorf("decode response: %w", err)
				}

				return &out, nil
			case resp.StatusCode == http.StatusTooManyRequests:
				last = &HTTPError{resp.StatusCode, string(b)}
				if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
					backoff = min(maxWait, time.Duration(s)*time.Second)
				}
			case resp.StatusCode >= 500:
				last = &HTTPError{resp.StatusCode, string(b)}
			default:
				return nil, &HTTPError{resp.StatusCode, string(b)}
			}
		}

		if attempt < retries {
			if err := c.wait(ctx, backoff); err != nil {
				return nil, err
			}
		}
	}

	return nil, fmt.Errorf("giving up after %d attempts: %w", retries+1, last)
}

// redactKey makes sure an error text never carries the API key.
func redactKey(err error, key string) error {
	if key == "" {
		return err
	}

	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), key, "***"))
}
