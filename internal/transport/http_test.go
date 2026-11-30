package transport

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/boy-hack/tiny-go-harness/llm"
)

func TestPostRetriesWithNotification(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "temporary", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ep, err := newCaller(Settings{
		ID: "test", BaseURL: server.URL, APIKey: "secret", Model: "model",
		HTTPClient: server.Client(), MaxRetries: 1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var retries []llm.RetryInfo
	ep.onRetry = func(info llm.RetryInfo) { retries = append(retries, info) }
	resp, err := ep.post(context.Background(), server.URL, nil, []byte(`{"input":"private"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if calls.Load() != 2 || len(retries) != 1 {
		t.Fatalf("calls = %d retries = %#v", calls.Load(), retries)
	}
	got := retries[0]
	if got.Provider != "test" || got.Attempt != 1 || got.Max != 1 || got.Delay != 200*time.Millisecond || got.Status != http.StatusInternalServerError {
		t.Fatalf("retry = %#v", got)
	}
	if !strings.Contains(got.Error, "provider http 500") || strings.Contains(got.Error, "secret") || strings.Contains(got.Error, "private") {
		t.Fatalf("error = %q", got.Error)
	}
}

func TestPostRetryNotificationBeforeExhaustedError(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "still unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	ep, err := newCaller(Settings{
		ID: "test", BaseURL: server.URL, APIKey: "secret", Model: "model",
		HTTPClient: server.Client(), MaxRetries: 1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var retries []llm.RetryInfo
	ep.onRetry = func(info llm.RetryInfo) { retries = append(retries, info) }
	_, err = ep.post(context.Background(), server.URL, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "provider http 503") {
		t.Fatalf("error = %v", err)
	}
	if calls.Load() != 2 || len(retries) != 1 || retries[0].Attempt != 1 || retries[0].Status != http.StatusServiceUnavailable {
		t.Fatalf("calls = %d retries = %#v", calls.Load(), retries)
	}
}

func TestPostNetworkFailureNotification(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	target := server.URL
	client := server.Client()
	server.Close()
	ep, err := newCaller(Settings{
		ID: "test", BaseURL: target, APIKey: "secret", Model: "model",
		HTTPClient: client, MaxRetries: 1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var retries []llm.RetryInfo
	ep.onRetry = func(info llm.RetryInfo) { retries = append(retries, info) }
	_, err = ep.post(context.Background(), target, nil, nil)
	if err == nil || len(retries) != 1 || retries[0].Error == "" || retries[0].Status != 0 {
		t.Fatalf("error = %v retries = %#v", err, retries)
	}
}

func TestCallStreamRetryEventUsesRequestObserver(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "temporary", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	var retries []llm.RetryInfo
	req := llm.Request{OnRetry: func(info llm.RetryInfo) { retries = append(retries, info) }}
	for _, err := range CallStream(context.Background(), Settings{
		ID: "test", BaseURL: server.URL, APIKey: "secret", Model: "model",
		HTTPClient: server.Client(), MaxRetries: 1,
	}, req, server.URL, nil, nil, func(io.Reader, func(llm.Event) error) (llm.Message, error) {
		return llm.Message{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "ok"}}}, nil
	}) {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 2 || len(retries) != 1 || retries[0].Status != http.StatusTooManyRequests {
		t.Fatalf("calls = %d retries = %#v", calls.Load(), retries)
	}
}

func TestCallRetryUsesRequestObserver(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "temporary", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer server.Close()

	var retries []llm.RetryInfo
	req := llm.Request{OnRetry: func(info llm.RetryInfo) { retries = append(retries, info) }}
	msg, err := Call(context.Background(), Settings{
		ID: "test", BaseURL: server.URL, APIKey: "secret", Model: "model",
		HTTPClient: server.Client(), MaxRetries: 1,
	}, req, server.URL, nil, nil, func([]byte) (llm.Message, error) {
		return llm.Message{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "ok"}}}, nil
	})
	if err != nil || msg.Text() != "ok" {
		t.Fatalf("message = %#v error = %v", msg, err)
	}
	if calls.Load() != 2 || len(retries) != 1 || retries[0].Status != http.StatusInternalServerError {
		t.Fatalf("calls = %d retries = %#v", calls.Load(), retries)
	}
}

func TestDefaultHTTPClientReusesPool(t *testing.T) {
	first := defaultHTTPClient()
	second := defaultHTTPClient()
	if first == nil || first != second {
		t.Fatalf("expected shared http.Client instance, got %p vs %p", first, second)
	}
}

func TestIdleReadCloserTimeoutAndRead(t *testing.T) {
	pr, pw := io.Pipe()
	reader := newIdleReadCloser(pr, 40*time.Millisecond)
	defer reader.Close()
	go func() {
		time.Sleep(10 * time.Millisecond)
		_, _ = pw.Write([]byte("chunk"))
	}()
	buf := make([]byte, 16)
	n, err := reader.Read(buf)
	if err != nil || string(buf[:n]) != "chunk" {
		t.Fatalf("read = (%q, %v)", string(buf[:n]), err)
	}
	_, err = reader.Read(buf)
	if err == nil || !strings.Contains(err.Error(), "stream idle") {
		t.Fatalf("expected idle timeout error, got %v", err)
	}
	_ = pw.Close()
}
