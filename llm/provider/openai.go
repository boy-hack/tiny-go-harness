package provider

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"strings"

	"github.com/boy-hack/tiny-go-harness/tools"

	"github.com/boy-hack/tiny-go-harness/internal/transport"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const openAIBaseURL = "https://api.openai.com/v1"

type OpenAI struct {
	BaseURL         string
	APIKey          string
	Model           string
	HTTP            *http.Client
	MaxRetries      int
	ReplayReasoning bool
}

func NewOpenAIProvider(baseURL, apiKey, model string) OpenAI {
	if baseURL == "" {
		baseURL = openAIBaseURL
	}
	return OpenAI{BaseURL: baseURL, APIKey: apiKey, Model: model}
}

func (p OpenAI) ID() string { return "openai" }

func (p OpenAI) SupportsImage() bool { return true }

func (p OpenAI) ModelLimits() (int, int) {
	model := canonicalModel(p.Model)
	switch {
	case strings.HasPrefix(model, "gpt-5"), strings.HasPrefix(model, "gpt-6"),
		strings.HasPrefix(model, "o1"), strings.HasPrefix(model, "o3"), strings.HasPrefix(model, "o4"):
		return 128000, 272000
	default:
		return 16384, 128000
	}
}

func (p OpenAI) settings() transport.Settings {
	baseURL := p.BaseURL
	if baseURL == "" {
		baseURL = openAIBaseURL
	}
	return transport.Settings{
		ID: "openai", Name: "OpenAI",
		BaseURL: baseURL, APIKey: p.APIKey, Model: p.Model,
		HTTPClient: p.HTTP, MaxRetries: p.MaxRetries, MaxTokens: maxOutput(p.ModelLimits()),
	}
}

func (p OpenAI) Complete(ctx context.Context, req llm.Request) (llm.Message, error) {
	cfg := p.settings()
	body, err := chatBody(cfg, req, false, p.assistantEncoder(), applyOpenAIThinking)
	return chatComplete(ctx, cfg, req, body, err)
}

func (p OpenAI) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	cfg := p.settings()
	body, err := chatBody(cfg, req, true, p.assistantEncoder(), applyOpenAIThinking)
	return chatStream(ctx, cfg, req, body, err)
}

func (p OpenAI) assistantEncoder() func(llm.Turn) (map[string]any, bool) {
	if p.ReplayReasoning {
		return deepSeekAssistant
	}
	return chatAssistant
}

func chatComplete(ctx context.Context, cfg transport.Settings, req llm.Request, body []byte, err error) (llm.Message, error) {
	if err != nil {
		return llm.Message{StopReason: llm.StopError, Error: err.Error()}, err
	}
	return transport.Call(ctx, cfg, req, transport.JoinURL(cfg.BaseURL, "/chat/completions"), chatAuth(cfg), body, parseChatComplete)
}

func chatStream(ctx context.Context, cfg transport.Settings, req llm.Request, body []byte, err error) iter.Seq2[llm.Event, error] {
	if err != nil {
		msg := llm.Message{StopReason: llm.StopError, Error: err.Error()}
		return func(yield func(llm.Event, error) bool) {
			yield(llm.Event{Type: llm.EventDone, Message: msg}, err)
		}
	}
	return transport.CallStream(ctx, cfg, req, transport.JoinURL(cfg.BaseURL, "/chat/completions"), chatAuth(cfg), body, parseChatStream)
}

func chatAuth(cfg transport.Settings) map[string]string {
	return map[string]string{"Authorization": "Bearer " + cfg.APIKey}
}

func chatBody(cfg transport.Settings, req llm.Request, stream bool, assistant func(llm.Turn) (map[string]any, bool), thinking func(map[string]any, transport.Settings, llm.Request)) ([]byte, error) {
	payload := map[string]any{
		"model":    cfg.Model,
		"messages": chatMessages(req, assistant),
	}
	if len(req.Tools) > 0 {
		payload["tools"] = completionsTools(req.Tools)
	}
	if maxTokens := outputTokens(cfg.MaxTokens, req.MaxTokens); maxTokens > 0 {
		payload["max_tokens"] = maxTokens
	}
	if thinking != nil {
		thinking(payload, cfg, req)
	}
	if stream {
		payload["stream"] = true
		payload["stream_options"] = map[string]any{"include_usage": true}
	}
	return json.Marshal(payload)
}

func maxOutput(output, _ int) int { return output }

func chatMessages(req llm.Request, assistant func(llm.Turn) (map[string]any, bool)) []any {
	var out []any
	for _, msg := range req.Messages {
		if msg.IsToolResult() {
			for _, block := range msg.ToolResults() {
				out = append(out, completionsToolMessage(block))
			}
			continue
		}
		switch msg.Role {
		case llm.RoleSystem:
			out = append(out, map[string]any{"role": "system", "content": msg.Text()})
		case llm.RoleUser:
			out = append(out, map[string]any{"role": "user", "content": completionsUserContent(msg)})
		case llm.RoleAssistant:
			if item, ok := assistant(msg); ok {
				out = append(out, item)
			}
		}
	}
	return out
}

func chatAssistant(msg llm.Turn) (map[string]any, bool) {
	item := map[string]any{"role": "assistant", "content": msg.Text()}
	calls := msg.ToolUses()
	if len(calls) > 0 {
		var encoded []any
		for _, call := range calls {
			encoded = append(encoded, map[string]any{
				"id":   call.ID,
				"type": "function",
				"function": map[string]any{
					"name":      call.Name,
					"arguments": transport.RawArguments(call.Input),
				},
			})
		}
		item["tool_calls"] = encoded
	}
	if msg.Text() == "" && len(calls) == 0 {
		return nil, false
	}
	return item, true
}

func applyOpenAIThinking(payload map[string]any, cfg transport.Settings, req llm.Request) {
	if !transport.ThinkingOn(cfg, req) {
		return
	}
	payload["thinking"] = map[string]any{"type": "enabled"}
	payload["reasoning_effort"] = openAIEffort(req.ReasoningEffort)
}

func openAIEffort(effort llm.Effort) string {
	switch effort {
	case llm.EffortLow:
		return string(llm.EffortLow)
	case llm.EffortMax, llm.EffortUltra:
		return string(llm.EffortMax)
	default:
		return string(llm.EffortHigh)
	}
}

func completionsUserContent(msg llm.Turn) any {
	var text string
	var parts []any
	hasImage := false
	for _, block := range msg.Content {
		switch block.Type {
		case llm.BlockText:
			text += block.Text
			parts = append(parts, map[string]any{"type": "text", "text": block.Text})
		case llm.BlockImage:
			if len(block.Data) == 0 {
				continue
			}
			hasImage = true
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": transport.DataURI(block.MediaType, block.Data)},
			})
		}
	}
	if !hasImage {
		return text
	}
	return parts
}

func completionsToolMessage(block llm.ContentBlock) map[string]any {
	return map[string]any{
		"role":         "tool",
		"tool_call_id": block.ToolUseID,
		"content":      completionsResultContent(block),
	}
}

func completionsResultContent(block llm.ContentBlock) any {
	var text string
	var parts []any
	hasImage := false
	for _, child := range block.Content {
		switch child.Type {
		case llm.BlockText:
			text += child.Text
			parts = append(parts, map[string]any{"type": "text", "text": child.Text})
		case llm.BlockImage:
			if len(child.Data) == 0 {
				continue
			}
			hasImage = true
			parts = append(parts, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": transport.DataURI(child.MediaType, child.Data)},
			})
		}
	}
	if !hasImage {
		return text
	}
	return parts
}

func completionsTools(tools []tools.Tool) []any {
	out := make([]any, 0, len(tools))
	for _, tool := range tools {
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        tool.Name,
				"description": tool.Description,
				"parameters":  transport.ToolSchema(tool),
			},
		})
	}
	return out
}

type oaiUsage struct {
	PromptTokens          transport.FlexInt `json:"prompt_tokens"`
	CompletionTokens      transport.FlexInt `json:"completion_tokens"`
	CachedTokens          transport.FlexInt `json:"cached_tokens"`
	PromptCacheHitTokens  transport.FlexInt `json:"prompt_cache_hit_tokens"`
	PromptCacheMissTokens transport.FlexInt `json:"prompt_cache_miss_tokens"`
	PromptTokensDetails   struct {
		CachedTokens     transport.FlexInt `json:"cached_tokens"`
		CacheWriteTokens transport.FlexInt `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens transport.FlexInt `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func (u oaiUsage) usage() llm.Usage {
	cached := int(u.PromptTokensDetails.CachedTokens)
	if cached == 0 {
		cached = int(u.CachedTokens)
	}
	if cached == 0 {
		cached = int(u.PromptCacheHitTokens)
	}
	written := int(u.PromptTokensDetails.CacheWriteTokens)
	if written == 0 {
		written = int(u.PromptCacheMissTokens)
	}
	prompt := int(u.PromptTokens)
	if cached < 0 {
		cached = 0
	}
	if written < 0 {
		written = 0
	}
	if cached > prompt {
		cached = prompt
	}
	if cached+written > prompt {
		written = prompt - cached
	}
	return llm.Usage{
		Input:      prompt - cached - written,
		Output:     int(u.CompletionTokens),
		CacheRead:  cached,
		CacheWrite: written,
		Reasoning:  int(u.CompletionTokensDetails.ReasoningTokens),
	}
}

type oaiToolCall struct {
	ID               string `json:"id"`
	ThoughtSignature string `json:"thought_signature"`
	Function         struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func parseChatComplete(body []byte) (llm.Message, error) {
	var decoded struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          json.RawMessage `json:"content"`
				ReasoningContent string          `json:"reasoning_content"`
				ToolCalls        []oaiToolCall   `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage oaiUsage `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return llm.Message{}, err
	}
	if decoded.Error != nil && decoded.Error.Message != "" {
		return llm.Message{StopReason: llm.StopError, Error: decoded.Error.Message}, nil
	}
	if len(decoded.Choices) == 0 {
		return llm.Message{StopReason: llm.StopError, Error: "empty response"}, nil
	}
	choice := decoded.Choices[0]
	msg := llm.Message{
		RawStopReason: choice.FinishReason,
		StopReason:    mapCompletionsStop(choice.FinishReason),
		Content:       completionsBlocks(contentText(choice.Message.Content), choice.Message.ReasoningContent, choice.Message.ToolCalls),
	}
	msg.Usage = decoded.Usage.usage()
	return msg, nil
}

func completionsBlocks(text, reasoning string, calls []oaiToolCall) []llm.ContentBlock {
	var blocks []llm.ContentBlock
	if reasoning != "" {
		blocks = append(blocks, llm.ContentBlock{Type: llm.BlockThinking, Thinking: reasoning})
	}
	if text != "" {
		blocks = append(blocks, llm.ContentBlock{Type: llm.BlockText, Text: text})
	}
	for i, call := range calls {
		id := call.ID
		if id == "" {
			id = transport.NewID("call", i+1)
		}
		blocks = append(blocks, llm.ContentBlock{
			Type:             llm.BlockToolUse,
			ID:               id,
			Name:             call.Function.Name,
			Input:            json.RawMessage(call.Function.Arguments),
			ThoughtSignature: call.ThoughtSignature,
		})
	}
	return blocks
}

func mapCompletionsStop(reason string) llm.StopReason {
	switch reason {
	case "stop", "":
		return llm.StopStop
	case "length":
		return llm.StopLength
	case "tool_calls":
		return llm.StopToolUse
	case "content_filter":
		return llm.StopError
	default:
		return llm.StopError
	}
}

func contentText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, part := range parts {
			b.WriteString(part.Text)
		}
		return b.String()
	}
	return ""
}

type toolAcc struct {
	id        string
	name      string
	arguments string
	signature string
	started   bool
}

func parseChatStream(r io.Reader, yield func(llm.Event) error) (llm.Message, error) {
	var text, reasoning strings.Builder
	calls := map[int]*toolAcc{}
	var order []int
	var finish string
	var usage oaiUsage
	var sawFinish bool
	err := transport.ReadSSE(r, func(_, data string) error {
		if data == "[DONE]" {
			return nil
		}
		var chunk struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					ToolCalls        []struct {
						Index            int    `json:"index"`
						ID               string `json:"id"`
						ThoughtSignature string `json:"thought_signature"`
						Function         struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage oaiUsage `json:"usage"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			return nil
		}
		if chunk.Usage.PromptTokens != 0 || chunk.Usage.CompletionTokens != 0 {
			usage = chunk.Usage
		}
		if len(chunk.Choices) == 0 {
			return nil
		}
		choice := chunk.Choices[0]
		if choice.FinishReason != "" {
			finish = choice.FinishReason
			sawFinish = true
		}
		if choice.Delta.Content != "" {
			text.WriteString(choice.Delta.Content)
			if err := yield(llm.Event{Type: llm.EventTextDelta, Text: choice.Delta.Content}); err != nil {
				return err
			}
		}
		if choice.Delta.ReasoningContent != "" {
			reasoning.WriteString(choice.Delta.ReasoningContent)
			if err := yield(llm.Event{Type: llm.EventThinkingDelta, Text: choice.Delta.ReasoningContent}); err != nil {
				return err
			}
		}
		for _, call := range choice.Delta.ToolCalls {
			acc := calls[call.Index]
			if acc == nil {
				acc = &toolAcc{}
				calls[call.Index] = acc
				order = append(order, call.Index)
			}
			if call.ID != "" {
				acc.id = call.ID
			}
			if call.Function.Name != "" {
				acc.name = call.Function.Name
			}
			if call.ThoughtSignature != "" {
				acc.signature = call.ThoughtSignature
			}
			if acc.id != "" && acc.name != "" && !acc.started {
				acc.started = true
				if err := yield(llm.Event{Type: llm.EventToolStart, Index: call.Index, ToolID: acc.id, ToolName: acc.name}); err != nil {
					return err
				}
			}
			if call.Function.Arguments != "" {
				acc.arguments += call.Function.Arguments
				if err := yield(llm.Event{Type: llm.EventToolDelta, Index: call.Index, Text: call.Function.Arguments}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return llm.Message{}, err
	}
	var encoded []oaiToolCall
	for _, index := range order {
		acc := calls[index]
		encoded = append(encoded, oaiToolCall{
			ID:               acc.id,
			ThoughtSignature: acc.signature,
			Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: acc.name, Arguments: acc.arguments},
		})
	}
	msg := llm.Message{
		RawStopReason: finish,
		StopReason:    mapCompletionsStop(finish),
		Content:       completionsBlocks(text.String(), reasoning.String(), encoded),
	}
	if !sawFinish {
		msg.StopReason = llm.StopError
		msg.Error = "incomplete_stream"
	}
	parsedUsage := usage.usage()
	msg.Usage = parsedUsage
	return msg, nil
}
