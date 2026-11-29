package provider

import (
	"context"
	"iter"
	"net/http"
	"strings"

	transport "github.com/boy-hack/tiny-go-harness/internal/llm"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const miniMaxBaseURL = "https://api.minimax.io/anthropic"

type MiniMax struct {
	BaseURL    string
	APIKey     string
	Model      string
	HTTP       *http.Client
	MaxRetries int
}

func NewMiniMaxProvider(baseURL, apiKey, model string) MiniMax {
	if baseURL == "" {
		baseURL = miniMaxBaseURL
	}
	return MiniMax{BaseURL: baseURL, APIKey: apiKey, Model: model}
}

func (p MiniMax) ID() string { return "minimax" }

func (p MiniMax) SupportsImage() bool { return true }

func (p MiniMax) ModelLimits() (int, int) {
	model := canonicalModel(p.Model)
	if strings.HasPrefix(model, "minimax-m2") || strings.HasPrefix(model, "minimax-m3") {
		return 131072, 204800
	}
	return 8192, 1000000
}

func (p MiniMax) settings() transport.Settings {
	baseURL := p.BaseURL
	if baseURL == "" {
		baseURL = miniMaxBaseURL
	}
	return transport.Settings{
		ID: "minimax", Name: "MiniMax",
		BaseURL: baseURL, APIKey: p.APIKey, Model: p.Model,
		HTTPClient: p.HTTP, MaxRetries: p.MaxRetries, MaxTokens: maxOutput(p.ModelLimits()),
	}
}

func (p MiniMax) Complete(ctx context.Context, req llm.Request) (llm.Message, error) {
	return anthropicCodec{}.complete(ctx, p.settings(), req)
}

func (p MiniMax) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	return anthropicCodec{}.stream(ctx, p.settings(), req)
}
