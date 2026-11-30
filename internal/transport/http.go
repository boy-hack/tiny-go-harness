package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/boy-hack/tiny-go-harness/llm"
)

const (
	headerTimeout   = 60 * time.Second
	idleTimeout     = 90 * time.Second
	completeTimeout = 10 * time.Minute
	maxErrorBody    = 8192
)

type FlexInt int

func (n *FlexInt) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	var whole int
	if err := json.Unmarshal(data, &whole); err == nil {
		*n = FlexInt(whole)
		return nil
	}
	var number float64
	if err := json.Unmarshal(data, &number); err != nil {
		return err
	}
	*n = FlexInt(number)
	return nil
}

var (
	sharedClientOnce sync.Once
	sharedClient     *http.Client
)

func defaultHTTPClient() *http.Client {
	sharedClientOnce.Do(func() {
		base, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			sharedClient = &http.Client{}
			return
		}
		cloned := base.Clone()
		cloned.ResponseHeaderTimeout = headerTimeout
		cloned.MaxIdleConnsPerHost = 16
		sharedClient = &http.Client{Transport: cloned}
	})
	return sharedClient
}

func (e *endpoint) post(ctx context.Context, target string, header map[string]string, body []byte) (*http.Response, error) {
	attempts := e.cfg.retryCount()
	var last error
	for attempt := 0; attempt <= attempts; attempt++ {
		if attempt > 0 {
			delay := retryDelay(attempt)
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		for key, value := range header {
			req.Header.Set(key, value)
		}
		resp, err := e.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			last = err
			if attempt < attempts {
				e.notifyRetry(attempt+1, attempts, retryDelay(attempt+1), last, 0)
			}
			continue
		}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			snippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
			resp.Body.Close()
			last = fmt.Errorf("provider http %d: %s", resp.StatusCode, bytes.TrimSpace(snippet))
			if attempt < attempts {
				e.notifyRetry(attempt+1, attempts, retryDelay(attempt+1), last, resp.StatusCode)
			}
			continue
		}
		return resp, nil
	}
	if last == nil {
		last = errors.New("provider request failed")
	}
	return nil, last
}

func retryDelay(attempt int) time.Duration {
	return time.Duration(200*(1<<uint(attempt-1))) * time.Millisecond
}

func (e *endpoint) notifyRetry(attempt, max int, delay time.Duration, err error, status int) {
	if e.onRetry == nil {
		return
	}
	e.onRetry(llm.RetryInfo{
		Provider: e.cfg.ID, Attempt: attempt, Max: max, Delay: delay,
		Error: err.Error(), Status: status,
	})
}

func httpError(status int, body []byte) string {
	var wrap struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &wrap) == nil {
		if wrap.Error.Message != "" {
			return wrap.Error.Message
		}
		if wrap.Message != "" {
			return wrap.Message
		}
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		return fmt.Sprintf("http %d", status)
	}
	return fmt.Sprintf("http %d: %s", status, text)
}

func ReadSSE(r io.Reader, fn func(event, data string) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	var event, data strings.Builder
	flush := func() error {
		if event.Len() == 0 && data.Len() == 0 {
			return nil
		}
		err := fn(event.String(), data.String())
		event.Reset()
		data.Reset()
		return err
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			value := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(value)
			continue
		}
		if strings.HasPrefix(line, "event:") {
			event.Reset()
			event.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "event:")))
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return flush()
}

type idleReadCloser struct {
	rc       io.ReadCloser
	idle     time.Duration
	timer    *time.Timer
	timedOut atomic.Bool
	closed   atomic.Bool
}

func newIdleReadCloser(rc io.ReadCloser, idle time.Duration) *idleReadCloser {
	reader := &idleReadCloser{rc: rc, idle: idle}
	reader.timer = time.AfterFunc(idle, func() {
		if reader.closed.Load() {
			return
		}
		reader.timedOut.Store(true)
		_ = reader.rc.Close()
	})
	return reader
}

func (i *idleReadCloser) Read(p []byte) (int, error) {
	if i.timedOut.Load() {
		return 0, fmt.Errorf("stream idle for %s", i.idle)
	}
	i.timer.Reset(i.idle)
	n, err := i.rc.Read(p)
	if err != nil {
		i.timer.Stop()
		if i.timedOut.Load() {
			return n, fmt.Errorf("stream idle for %s", i.idle)
		}
		return n, err
	}
	i.timer.Reset(i.idle)
	return n, nil
}

func (i *idleReadCloser) Close() error {
	i.closed.Store(true)
	i.timer.Stop()
	return i.rc.Close()
}

func (e *endpoint) streamBody(body io.ReadCloser) io.ReadCloser {
	if e.customClient {
		return body
	}
	return newIdleReadCloser(body, idleTimeout)
}
