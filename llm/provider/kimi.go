package provider

import (
	"context"
	"iter"
	"net/http"
	"strings"

	transport "github.com/boy-hack/tiny-go-harness/internal/llm"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const kimiBaseURL = "https://api.moonshot.cn/v1"

type Kimi struct {
	BaseURL    string
	APIKey     string
	Model      string
	Reasoning  string
	HTTP       *http.Client
	MaxRetries int
}

func NewKimiProvider(baseURL, apiKey, model, reasoning string) Kimi {
	if baseURL == "" {
		baseURL = kimiBaseURL
	}
	return Kimi{BaseURL: baseURL, APIKey: apiKey, Model: model, Reasoning: reasoning}
}

func (p Kimi) ID() string { return "kimi" }

func (p Kimi) SupportsImage() bool { return true }

func (p Kimi) ModelLimits() (int, int) {
	model := kimiModelID(p.Model)
	switch {
	case strings.HasPrefix(model, "kimi-k3"):
		return 131072, 262144
	case strings.HasPrefix(model, "kimi-k2"):
		return 16384, 262144
	default:
		return 8192, 131072
	}
}

func (p Kimi) settings() transport.Settings {
	baseURL := p.BaseURL
	if baseURL == "" {
		baseURL = kimiBaseURL
	}
	return transport.Settings{
		ID: "kimi", Name: "Kimi",
		BaseURL: baseURL, APIKey: p.APIKey, Model: p.Model,
		HTTPClient: p.HTTP, MaxRetries: p.MaxRetries, MaxTokens: maxOutput(p.ModelLimits()),
	}
}

func (p Kimi) Complete(ctx context.Context, req llm.Request) (llm.Message, error) {
	cfg := p.settings()
	body, err := p.body(cfg, req, false)
	return chatComplete(ctx, cfg, req, body, err)
}

func (p Kimi) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	cfg := p.settings()
	body, err := p.body(cfg, req, true)
	return chatStream(ctx, cfg, req, body, err)
}

func (p Kimi) body(cfg transport.Settings, req llm.Request, stream bool) ([]byte, error) {
	replay := kimiReplay(cfg.Model, transport.ThinkingOn(cfg, req))
	return chatBody(cfg, req, stream, func(msg llm.Turn) (map[string]any, bool) {
		return kimiAssistant(msg, replay)
	}, p.thinking)
}

func (p Kimi) thinking(payload map[string]any, cfg transport.Settings, req llm.Request) {
	if kimiK3(cfg.Model) {
		effort := req.ReasoningEffort
		if effort == "" {
			effort = llm.Effort(p.Reasoning)
		}
		if wire := kimiEffort(effort); wire != "" {
			payload["reasoning_effort"] = wire
		}
		return
	}
	if kimiK27(cfg.Model) {
		return
	}
	if transport.ThinkingOn(cfg, req) {
		payload["thinking"] = map[string]any{"type": "enabled", "keep": "all"}
	}
}

func kimiAssistant(msg llm.Turn, replay bool) (map[string]any, bool) {
	item, ok := chatAssistant(msg)
	if !ok {
		if !replay || msg.Thinking() == "" {
			return nil, false
		}
		item = map[string]any{"role": "assistant", "content": ""}
	}
	if replay {
		item["reasoning_content"] = msg.Thinking()
	}
	return item, true
}

func kimiModelID(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(model, "/"); i >= 0 {
		model = model[i+1:]
	}
	return model
}

func kimiK3(model string) bool {
	return strings.HasPrefix(kimiModelID(model), "kimi-k3")
}

func kimiK27(model string) bool {
	return strings.HasPrefix(kimiModelID(model), "kimi-k2.7-code")
}

func kimiReplay(model string, on bool) bool {
	if kimiK3(model) || kimiK27(model) {
		return true
	}
	return on
}

func kimiEffort(effort llm.Effort) string {
	switch effort {
	case llm.EffortLow:
		return string(llm.EffortLow)
	case llm.EffortMedium, llm.EffortHigh, llm.EffortXHigh:
		return string(llm.EffortHigh)
	case llm.EffortMax, llm.EffortUltra:
		return string(llm.EffortMax)
	default:
		return ""
	}
}
