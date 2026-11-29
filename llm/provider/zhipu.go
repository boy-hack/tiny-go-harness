package provider

import (
	"context"
	"iter"
	"net/http"
	"strings"

	transport "github.com/boy-hack/tiny-go-harness/internal/llm"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const zhipuBaseURL = "https://open.bigmodel.cn/api/coding/paas/v4"

type Zhipu struct {
	BaseURL    string
	APIKey     string
	Model      string
	HTTP       *http.Client
	MaxRetries int
}

func NewZhipuProvider(baseURL, apiKey, model string) Zhipu {
	if baseURL == "" {
		baseURL = zhipuBaseURL
	}
	return Zhipu{BaseURL: baseURL, APIKey: apiKey, Model: model}
}

func (p Zhipu) ID() string { return "zhipu" }

func (p Zhipu) SupportsImage() bool { return true }

func (p Zhipu) ModelLimits() (int, int) {
	model := canonicalModel(p.Model)
	if strings.HasPrefix(model, "glm-5") {
		return 131072, 202752
	}
	return 65536, 131072
}

func (p Zhipu) settings() transport.Settings {
	baseURL := p.BaseURL
	if baseURL == "" {
		baseURL = zhipuBaseURL
	}
	return transport.Settings{
		ID: "zhipu", Name: "Zhipu",
		BaseURL: baseURL, APIKey: p.APIKey, Model: p.Model,
		HTTPClient: p.HTTP, MaxRetries: p.MaxRetries, MaxTokens: maxOutput(p.ModelLimits()),
	}
}

func (p Zhipu) Complete(ctx context.Context, req llm.Request) (llm.Message, error) {
	cfg := p.settings()
	body, err := chatBody(cfg, req, false, chatAssistant, applyZhipuThinking)
	return chatComplete(ctx, cfg, req, body, err)
}

func (p Zhipu) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	cfg := p.settings()
	body, err := chatBody(cfg, req, true, chatAssistant, applyZhipuThinking)
	return chatStream(ctx, cfg, req, body, err)
}

func applyZhipuThinking(payload map[string]any, cfg transport.Settings, req llm.Request) {
	if transport.ThinkingOn(cfg, req) {
		payload["thinking"] = map[string]any{"type": "enabled", "clear_thinking": false}
	}
}
