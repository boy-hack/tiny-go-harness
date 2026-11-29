package transport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strings"

	"github.com/boy-hack/tiny-go-harness/llm"
)

// Settings is one vendor endpoint. The vendor owns the wire format.
type Settings struct {
	ID         string
	Name       string
	BaseURL    string
	APIKey     string
	Model      string
	Headers    map[string]string
	Thinking   bool
	HTTPClient *http.Client
	// Zero means 2. Negative disables retries.
	MaxRetries int
	// MaxTokens is the provider-selected default. An explicit llm.Request value wins.
	MaxTokens int
	NoImage   bool
}

type endpoint struct {
	cfg          Settings
	http         *http.Client
	customClient bool
	onRetry      func(llm.RetryInfo)
}

func (c Settings) retryCount() int {
	if c.MaxRetries < 0 {
		return 0
	}
	if c.MaxRetries == 0 {
		return 2
	}
	return c.MaxRetries
}

func newCaller(cfg Settings, onRetry func(llm.RetryInfo)) (*endpoint, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, errors.New("provider model is required")
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("provider api key is required")
	}
	parsed, err := url.Parse(cfg.BaseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("provider base url %q is invalid", cfg.BaseURL)
	}

	if cfg.ID == "" {
		cfg.ID = "provider"
	}
	if cfg.Name == "" {
		cfg.Name = cfg.ID
	}
	ep := &endpoint{cfg: cfg, customClient: cfg.HTTPClient != nil, onRetry: onRetry}
	if cfg.HTTPClient != nil {
		ep.http = cfg.HTTPClient
	} else {
		ep.http = defaultHTTPClient()
	}
	return ep, nil
}

func requestHeaders(cfg Settings, vendor map[string]string, stream bool) map[string]string {
	header := map[string]string{
		"Content-Type": "application/json",
		"User-Agent":   "tiny-go-harness",
	}
	if stream {
		header["Accept"] = "text/event-stream"
	}
	for key, value := range vendor {
		header[key] = value
	}
	for key, value := range cfg.Headers {
		header[key] = value
	}
	return header
}

func Call(ctx context.Context, cfg Settings, req llm.Request, path string, headers map[string]string, body []byte, parse func([]byte) (llm.Message, error)) (llm.Message, error) {
	ep, err := newCaller(cfg, req.OnRetry)
	if err != nil {
		return failureMessage(err), err
	}
	if err := rejectImage(cfg, req); err != nil {
		return failureMessage(err), err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, completeTimeout)
		defer cancel()
	}
	resp, err := ep.post(ctx, path, requestHeaders(cfg, headers, false), body)
	if err != nil {
		return failureMessage(err), err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return failureMessage(err), err
	}
	if resp.StatusCode >= 400 {
		msg := llm.Message{StopReason: llm.StopError, Error: httpError(resp.StatusCode, raw)}
		return msg, errors.New(msg.Error)
	}
	msg, err := parse(raw)
	if err != nil {
		return failureMessage(err), err
	}
	msg = finalize(msg)
	if msg.StopReason == llm.StopError || msg.StopReason == llm.StopAborted {
		if msg.Error == "" {
			msg.Error = string(msg.StopReason)
		}
		return msg, errors.New(msg.Error)
	}
	return msg, nil
}

func CallStream(ctx context.Context, cfg Settings, req llm.Request, path string, headers map[string]string, body []byte, parse func(io.Reader, func(llm.Event) error) (llm.Message, error)) iter.Seq2[llm.Event, error] {
	return func(yield func(llm.Event, error) bool) {
		ep, err := newCaller(cfg, req.OnRetry)
		if err != nil {
			yield(llm.Event{Type: llm.EventDone, Message: failureMessage(err)}, err)
			return
		}
		if err := rejectImage(cfg, req); err != nil {
			yield(llm.Event{Type: llm.EventDone, Message: failureMessage(err)}, err)
			return
		}
		resp, err := ep.post(ctx, path, requestHeaders(cfg, headers, true), body)
		if err != nil {
			yield(llm.Event{Type: llm.EventDone, Message: failureMessage(err)}, err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
			msg := llm.Message{StopReason: llm.StopError, Error: httpError(resp.StatusCode, raw)}
			yield(llm.Event{Type: llm.EventDone, Message: msg}, errors.New(msg.Error))
			return
		}
		reader := ep.streamBody(resp.Body)
		defer reader.Close()
		msg, err := parse(reader, func(event llm.Event) error {
			if !yield(event, nil) {
				return errStopYield
			}
			return nil
		})
		if err != nil {
			if errors.Is(err, errStopYield) {
				return
			}
			yield(llm.Event{Type: llm.EventDone, Message: failureMessage(err)}, err)
			return
		}
		msg = finalize(msg)
		var done error
		if msg.StopReason == llm.StopError || msg.StopReason == llm.StopAborted {
			if msg.Error == "" {
				msg.Error = string(msg.StopReason)
			}
			done = errors.New(msg.Error)
		}
		yield(llm.Event{Type: llm.EventDone, Message: msg}, done)
	}
}
func HasImage(req llm.Request) bool {
	var walk func([]llm.ContentBlock) bool
	walk = func(blocks []llm.ContentBlock) bool {
		for _, block := range blocks {
			if block.Type == llm.BlockImage || walk(block.Content) {
				return true
			}
		}
		return false
	}
	for _, turn := range req.Messages {
		if walk(turn.Content) {
			return true
		}
	}
	return false
}

func rejectImage(cfg Settings, req llm.Request) error {
	if cfg.NoImage && HasImage(req) {
		return fmt.Errorf("%s does not accept images", cfg.ID)
	}
	return nil
}
