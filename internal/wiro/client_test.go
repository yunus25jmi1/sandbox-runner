package wiro

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChatCompletionsRequestShape(t *testing.T) {
	var gotMethod, gotPath, gotAuth, gotContentType string
	var gotBody ChatRequest

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"chatcmpl-1",
			"model":"openai/gpt-5-4",
			"choices":[{"index":0,"message":{"role":"assistant","content":"4"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}
		}`))
	}))
	defer server.Close()

	client := NewClient("test-key", time.Second)
	client.BaseURL = server.URL

	resp, err := client.ChatCompletions(context.Background(), ChatRequest{
		Model: "openai/gpt-5-4",
		Messages: []Message{
			{Role: "system", Content: "Answer briefly."},
			{Role: "user", Content: "2+2?"},
		},
	})
	if err != nil {
		t.Fatalf("ChatCompletions() error = %v", err)
	}

	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want POST", gotMethod)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", gotPath)
	}
	if gotAuth != "Bearer test-key" {
		t.Errorf("Authorization = %q, want Bearer test-key", gotAuth)
	}
	if !strings.HasPrefix(gotContentType, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", gotContentType)
	}
	if gotBody.Model != "openai/gpt-5-4" {
		t.Errorf("model = %q, want openai/gpt-5-4", gotBody.Model)
	}
	if len(gotBody.Messages) != 2 || gotBody.Messages[1].Content != "2+2?" {
		t.Errorf("messages = %+v, want two messages ending with user prompt", gotBody.Messages)
	}
	if len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "4" {
		t.Fatalf("response choices = %+v, want one choice with content 4", resp.Choices)
	}
	if resp.Usage == nil || resp.Usage.TotalTokens != 6 {
		t.Errorf("usage = %+v, want total_tokens 6", resp.Usage)
	}
}

func TestChatCompletionsBaseURLWithV1Suffix(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer server.Close()

	client := NewClient("test-key", time.Second)
	client.BaseURL = server.URL + "/v1/"

	if _, err := client.ChatCompletions(context.Background(), ChatRequest{
		Model:    "openai/gpt-5-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}); err != nil {
		t.Fatalf("ChatCompletions() error = %v", err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q, want /v1/chat/completions", gotPath)
	}
}

func TestChatCompletionsTimeout(t *testing.T) {
	unblock := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-unblock
	}))
	defer server.Close()
	defer close(unblock)

	client := NewClient("test-key", 50*time.Millisecond)
	client.BaseURL = server.URL

	start := time.Now()
	_, err := client.ChatCompletions(context.Background(), ChatRequest{
		Model:    "openai/gpt-5-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("ChatCompletions() error = nil, want timeout")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("request took %s, want timeout near 50ms", elapsed)
	}
}

func TestChatCompletionsNon2xxMapping(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantCode   string
		wantMsg    string
		wantInText string
	}{
		{
			name:       "unauthorized",
			status:     http.StatusUnauthorized,
			body:       `{"error":{"message":"invalid api key","type":"authentication_error","code":"unauthorized"}}`,
			wantCode:   "unauthorized",
			wantMsg:    "invalid api key",
			wantInText: "status 401",
		},
		{
			name:       "rate limited",
			status:     http.StatusTooManyRequests,
			body:       `{"error":{"message":"slow down","type":"rate_limit_error"}}`,
			wantCode:   "rate_limit_error",
			wantMsg:    "slow down",
			wantInText: "status 429",
		},
		{
			name:       "plain text upstream failure",
			status:     http.StatusInternalServerError,
			body:       "upstream exploded",
			wantInText: "upstream exploded",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			client := NewClient("test-key", time.Second)
			client.BaseURL = server.URL

			_, err := client.ChatCompletions(context.Background(), ChatRequest{
				Model:    "openai/gpt-5-4",
				Messages: []Message{{Role: "user", Content: "hi"}},
			})
			if err == nil {
				t.Fatal("ChatCompletions() error = nil, want ErrUpstream")
			}
			var upstream *ErrUpstream
			if !errors.As(err, &upstream) {
				t.Fatalf("error = %T (%v), want *ErrUpstream", err, err)
			}
			if upstream.StatusCode != tt.status {
				t.Errorf("StatusCode = %d, want %d", upstream.StatusCode, tt.status)
			}
			if upstream.Code != tt.wantCode {
				t.Errorf("Code = %q, want %q", upstream.Code, tt.wantCode)
			}
			if upstream.Message != tt.wantMsg {
				t.Errorf("Message = %q, want %q", upstream.Message, tt.wantMsg)
			}
			if upstream.Body == "" {
				t.Error("Body is empty, want raw upstream body")
			}
			if !strings.Contains(err.Error(), tt.wantInText) {
				t.Errorf("Error() = %q, want substring %q", err.Error(), tt.wantInText)
			}
		})
	}
}

func TestChatCompletionsValidation(t *testing.T) {
	client := NewClient("", time.Second)
	if _, err := client.ChatCompletions(context.Background(), ChatRequest{
		Model:    "openai/gpt-5-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	}); err == nil {
		t.Error("empty API key: error = nil, want error")
	}

	client = NewClient("test-key", time.Second)
	if _, err := client.ChatCompletions(context.Background(), ChatRequest{}); err == nil {
		t.Error("empty request: error = nil, want error")
	}
}
