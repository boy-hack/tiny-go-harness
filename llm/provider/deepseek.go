package provider

import (
	"context"
	"iter"
	"net/http"
	"strings"

	transport "github.com/boy-hack/tiny-go-harness/internal/llm"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const deepSeekBaseURL = "https://api.deepseek.com"

type DeepSeek struct {
	BaseURL    string
	APIKey     string
	Model      string
	Reasoning  string
	HTTP       *http.Client
	MaxRetries int
}

func NewDeepSeekProvider(baseURL, apiKey, model, reasoning string) DeepSeek {
	if baseURL == "" {
		baseURL = deepSeekBaseURL
	}
	return DeepSeek{BaseURL: baseURL, APIKey: apiKey, Model: model, Reasoning: reasoning}
}

func (p DeepSeek) ID() string { return "deepseek" }

func (p DeepSeek) SupportsImage() bool { return false }

func (p DeepSeek) ModelLimits() (int, int) {
	model := canonicalModel(p.Model)
	if strings.HasPrefix(model, "deepseek-v4") || strings.HasPrefix(model, "deepseek-flash") {
		return 384000, 1000000
	}
	return 8192, 128000
}

func (p DeepSeek) settings() transport.Settings {
	baseURL := p.BaseURL
	if baseURL == "" {
		baseURL = deepSeekBaseURL
	}
	return transport.Settings{
		ID: "deepseek", Name: "DeepSeek",
		BaseURL: baseURL, APIKey: p.APIKey, Model: p.Model,
		NoImage: true, HTTPClient: p.HTTP, MaxRetries: p.MaxRetries, MaxTokens: maxOutput(p.ModelLimits()),
	}
}

func (p DeepSeek) Complete(ctx context.Context, req llm.Request) (llm.Message, error) {
	cfg := p.settings()
	body, err := chatBody(cfg, req, false, deepSeekAssistant, p.thinking)
	return chatComplete(ctx, cfg, req, body, err)
}

func (p DeepSeek) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	cfg := p.settings()
	body, err := chatBody(cfg, req, true, deepSeekAssistant, p.thinking)
	return chatStream(ctx, cfg, req, body, err)
}

func (p DeepSeek) thinking(payload map[string]any, cfg transport.Settings, req llm.Request) {
	if !transport.ThinkingOn(cfg, req) && p.Reasoning == "" && req.ReasoningEffort == "" {
		return
	}
	payload["thinking"] = map[string]any{"type": "enabled"}
	effort := string(req.ReasoningEffort)
	if effort == "" {
		effort = p.Reasoning
	}
	if effort == "" {
		effort = string(llm.EffortMedium)
	}
	payload["reasoning_effort"] = effort
}

func deepSeekAssistant(msg llm.Turn) (map[string]any, bool) {
	item, ok := chatAssistant(msg)
	if !ok {
		return nil, false
	}
	if len(msg.ToolUses()) > 0 {
		item["reasoning_content"] = msg.Thinking()
	}
	return item, true
}
