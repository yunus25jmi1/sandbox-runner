// Package wiro is a minimal client for Wiro's OpenAI-compatible chat
// completions gateway. It has no SDK dependency.
package wiro

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the Wiro LLM gateway origin. The client appends
	// /v1/chat/completions unless the configured base URL already ends in /v1.
	DefaultBaseURL = "https://llm.wiro.ai"
	// DefaultTimeout bounds one chat completion request when the client's
	// Timeout is zero or negative.
	DefaultTimeout = 30 * time.Second

	maxSuccessBodyBytes = 1 << 20
	maxErrorBodyBytes   = 64 << 10
)

// Message is one OpenAI-style chat message.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatRequest is the request body for POST /v1/chat/completions.
type ChatRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
}

// ChatResponse is the subset of the OpenAI-style response the client needs.
type ChatResponse struct {
	ID      string   `json:"id"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   *Usage   `json:"usage,omitempty"`
}

// Choice is one completion choice returned by the gateway.
type Choice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`
}

// Usage reports token counts for a completed request.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ErrUpstream is returned when the gateway responds with a non-2xx status.
type ErrUpstream struct {
	StatusCode int
	Code       string
	Message    string
	Body       string
}

func (e *ErrUpstream) Error() string {
	msg := fmt.Sprintf("wiro: upstream returned status %d", e.StatusCode)
	switch {
	case e.Code != "" && e.Message != "":
		return fmt.Sprintf("%s (%s): %s", msg, e.Code, e.Message)
	case e.Message != "":
		return fmt.Sprintf("%s: %s", msg, e.Message)
	case e.Code != "":
		return fmt.Sprintf("%s (%s)", msg, e.Code)
	case e.Body != "":
		return fmt.Sprintf("%s: %s", msg, e.Body)
	default:
		return msg
	}
}

// Client calls the Wiro chat completions endpoint. The zero value is not
// usable; construct one with NewClient or set the fields directly.
type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	Timeout    time.Duration
}

// NewClient returns a client for the default Wiro gateway with a per-request
// context timeout.
func NewClient(apiKey string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Client{
		BaseURL:    DefaultBaseURL,
		APIKey:     apiKey,
		HTTPClient: http.DefaultClient,
		Timeout:    timeout,
	}
}

// ChatCompletions sends one non-streaming chat completion request.
func (c *Client) ChatCompletions(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if c == nil {
		return nil, errors.New("wiro: nil client")
	}
	if c.APIKey == "" {
		return nil, errors.New("wiro: API key is required")
	}
	if req.Model == "" {
		return nil, errors.New("wiro: model is required")
	}
	if len(req.Messages) == 0 {
		return nil, errors.New("wiro: at least one message is required")
	}

	payload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("wiro: encode request: %w", err)
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(), bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("wiro: build request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("wiro: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, upstreamError(resp)
	}

	var out ChatResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxSuccessBodyBytes)).Decode(&out); err != nil {
		return nil, fmt.Errorf("wiro: decode response: %w", err)
	}
	return &out, nil
}

func (c *Client) endpoint() string {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

func upstreamError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	upstream := &ErrUpstream{
		StatusCode: resp.StatusCode,
		Body:       strings.TrimSpace(string(body)),
	}
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil {
		upstream.Message = envelope.Error.Message
		upstream.Code = envelope.Error.Code
		if upstream.Code == "" {
			upstream.Code = envelope.Error.Type
		}
	}
	return upstream
}
