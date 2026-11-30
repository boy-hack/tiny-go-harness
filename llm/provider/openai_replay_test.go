package provider

import (
	"encoding/json"
	"testing"

	"github.com/boy-hack/tiny-go-harness/llm"
)

func TestOpenAIReplayReasoningOption(t *testing.T) {
	req := llm.Request{
		Messages: []llm.Turn{
			{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "hi"}}},
			{
				Role: llm.RoleAssistant,
				Content: []llm.ContentBlock{
					{Type: llm.BlockThinking, Thinking: "step by step"},
					{Type: llm.BlockToolUse, ID: "call_1", Name: "read_file", Input: json.RawMessage(`{"path":"a.go"}`)},
				},
			},
		},
	}

	defaultProvider := OpenAI{Model: "gpt-5"}
	bodyDefault, err := chatBody(defaultProvider.settings(), req, false, defaultProvider.assistantEncoder(), applyOpenAIThinking)
	if err != nil {
		t.Fatal(err)
	}
	var decodedDefault struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(bodyDefault, &decodedDefault); err != nil {
		t.Fatal(err)
	}
	if _, ok := decodedDefault.Messages[1]["reasoning_content"]; ok {
		t.Fatalf("default OpenAI provider should not emit reasoning_content: %s", string(bodyDefault))
	}

	replayProvider := OpenAI{Model: "deepseek-chat", ReplayReasoning: true}
	bodyReplay, err := chatBody(replayProvider.settings(), req, false, replayProvider.assistantEncoder(), applyOpenAIThinking)
	if err != nil {
		t.Fatal(err)
	}
	var decodedReplay struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(bodyReplay, &decodedReplay); err != nil {
		t.Fatal(err)
	}
	if got, _ := decodedReplay.Messages[1]["reasoning_content"].(string); got != "step by step" {
		t.Fatalf("expected reasoning_content replay, got %q in %s", got, string(bodyReplay))
	}
}
