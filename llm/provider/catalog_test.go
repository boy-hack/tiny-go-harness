package provider

import (
	"encoding/json"
	"testing"

	"github.com/boy-hack/tiny-go-harness/internal/transport"
	"github.com/boy-hack/tiny-go-harness/llm"
)

func TestModelOutputDefaults(t *testing.T) {
	for _, test := range []struct {
		name string
		got  int
		want int
	}{
		{"openai reasoning", maxOutput(NewOpenAIProvider("", "key", "openai/gpt-5.6-sol").ModelLimits()), 128000},
		{"openai unknown", maxOutput(NewOpenAIProvider("", "key", "custom-model").ModelLimits()), 16384},
		{"anthropic claude", maxOutput(NewAnthropicProvider("", "key", "claude-sonnet-4-6").ModelLimits()), 64000},
		{"anthropic custom endpoint", maxOutput(NewAnthropicProvider("https://ark.example", "key", "doubao-seed-code-preview-latest").ModelLimits()), 16384},
		{"deepseek v4", maxOutput(NewDeepSeekProvider("", "key", "deepseek-v4-pro", "").ModelLimits()), 384000},
		{"gemini 3", maxOutput(NewGeminiProvider("", "key", "gemini-3-pro-preview").ModelLimits()), 65536},
		{"grok 4", maxOutput(NewGrokProvider("", "key", "grok-4.7").ModelLimits()), 131072},
		{"kimi k3", maxOutput(NewKimiProvider("", "key", "moonshotai/kimi-k3.1-pro", "").ModelLimits()), 131072},
		{"minimax m3", maxOutput(NewMiniMaxProvider("", "key", "MiniMax-M3.1").ModelLimits()), 131072},
		{"zhipu glm5", maxOutput(NewZhipuProvider("", "key", "glm-5.3").ModelLimits()), 131072},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.got != test.want {
				t.Fatalf("max tokens = %d, want %d", test.got, test.want)
			}
		})
	}
}

func TestExplicitMaxTokensOverridesModelDefault(t *testing.T) {
	for _, test := range []struct {
		name    string
		cfg     transport.Settings
		request int
		key     string
		body    func(transport.Settings, llm.Request) ([]byte, error)
	}{
		{"chat", NewOpenAIProvider("", "key", "gpt-5.6-sol").settings(), 512, "max_tokens", func(cfg transport.Settings, req llm.Request) ([]byte, error) {
			return chatBody(cfg, req, false, chatAssistant, nil)
		}},
		{"anthropic", NewAnthropicProvider("", "key", "claude-sonnet-4-6").settings(), 512, "max_tokens", func(cfg transport.Settings, req llm.Request) ([]byte, error) {
			return anthropicCodec{}.body(cfg, req, false)
		}},
		{"gemini", NewGeminiProvider("", "key", "gemini-3-pro").settings(), 512, "maxOutputTokens", func(cfg transport.Settings, req llm.Request) ([]byte, error) {
			return googleCodec{}.body(cfg, req, false)
		}},
		{"grok", NewGrokProvider("", "key", "grok-4.7").settings(), 512, "max_output_tokens", func(cfg transport.Settings, req llm.Request) ([]byte, error) {
			return grokBody(cfg, req, false)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, err := test.body(test.cfg, llm.Request{MaxTokens: test.request})
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			if test.name == "gemini" {
				payload = payload["generationConfig"].(map[string]any)
			}
			if payload[test.key] != float64(test.request) {
				t.Fatalf("body = %s", raw)
			}
		})
	}
}

func TestSystemMessageReachesProviderPayload(t *testing.T) {
	request := llm.Request{Messages: []llm.Turn{
		{Role: llm.RoleSystem, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "first"}}},
		{Role: llm.RoleSystem, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "second"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "hello"}}},
	}}
	for _, test := range []struct {
		name  string
		body  func() ([]byte, error)
		check func(map[string]any) bool
	}{
		{"chat", func() ([]byte, error) {
			return chatBody(NewOpenAIProvider("", "key", "model").settings(), request, false, chatAssistant, nil)
		}, func(payload map[string]any) bool {
			messages := payload["messages"].([]any)
			return messages[0].(map[string]any)["role"] == "system" && messages[0].(map[string]any)["content"] == "first" &&
				messages[1].(map[string]any)["role"] == "system" && messages[1].(map[string]any)["content"] == "second" &&
				len(messages) == 3
		}},
		{"anthropic", func() ([]byte, error) {
			return anthropicCodec{}.body(NewAnthropicProvider("", "key", "model").settings(), request, false)
		}, func(payload map[string]any) bool {
			blocks, ok := payload["system"].([]any)
			if !ok || len(blocks) != 1 {
				return false
			}
			block, ok := blocks[0].(map[string]any)
			if !ok {
				return false
			}
			cc, ok := block["cache_control"].(map[string]any)
			return ok && cc["type"] == "ephemeral" && block["text"] == "first\n\nsecond" && len(payload["messages"].([]any)) == 1
		}},
		{"gemini", func() ([]byte, error) {
			return googleCodec{}.body(NewGeminiProvider("", "key", "model").settings(), request, false)
		}, func(payload map[string]any) bool {
			instruction := payload["systemInstruction"].(map[string]any)
			return instruction["parts"].([]any)[0].(map[string]any)["text"] == "first\n\nsecond" && len(payload["contents"].([]any)) == 1
		}},
		{"grok", func() ([]byte, error) {
			return grokBody(NewGrokProvider("", "key", "model").settings(), request, false)
		}, func(payload map[string]any) bool {
			return payload["instructions"] == "first\n\nsecond" && len(payload["input"].([]any)) == 1
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, err := test.body()
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			if !test.check(payload) {
				t.Fatalf("body = %s", raw)
			}
		})
	}
}
