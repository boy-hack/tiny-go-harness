package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"strings"

	"github.com/boy-hack/tiny-go-harness/tools"

	"github.com/boy-hack/tiny-go-harness/internal/transport"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const anthropicBaseURL = "https://api.anthropic.com"

type Anthropic struct {
	BaseURL    string
	APIKey     string
	Model      string
	HTTP       *http.Client
	MaxRetries int
}

func NewAnthropicProvider(baseURL, apiKey, model string) Anthropic {
	if baseURL == "" {
		baseURL = anthropicBaseURL
	}
	return Anthropic{BaseURL: baseURL, APIKey: apiKey, Model: model}
}

func (p Anthropic) ID() string { return "anthropic" }

func (p Anthropic) SupportsImage() bool { return true }

func (p Anthropic) ModelLimits() (int, int) {
	model := canonicalModel(p.Model)
	switch {
	case strings.HasPrefix(model, "claude-"), strings.HasPrefix(model, "claude."):
		return 64000, 200000
	default:
		return 16384, 200000
	}
}

func (p Anthropic) settings() transport.Settings {
	baseURL := p.BaseURL
	if baseURL == "" {
		baseURL = anthropicBaseURL
	}
	return transport.Settings{
		ID: "anthropic", Name: "Anthropic",
		BaseURL: baseURL, APIKey: p.APIKey, Model: p.Model,
		HTTPClient: p.HTTP, MaxRetries: p.MaxRetries, MaxTokens: maxOutput(p.ModelLimits()),
	}
}

func (p Anthropic) Complete(ctx context.Context, req llm.Request) (llm.Message, error) {
	return anthropicCodec{}.complete(ctx, p.settings(), req)
}

func (p Anthropic) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	return anthropicCodec{}.stream(ctx, p.settings(), req)
}

type anthropicCodec struct{}

func (c anthropicCodec) complete(ctx context.Context, cfg transport.Settings, req llm.Request) (llm.Message, error) {
	body, err := c.body(cfg, req, false)
	if err != nil {
		return llm.Message{StopReason: llm.StopError, Error: err.Error()}, err
	}
	return transport.Call(ctx, cfg, req, c.path(cfg, false), c.headers(cfg), body, c.parseComplete)
}

func (c anthropicCodec) stream(ctx context.Context, cfg transport.Settings, req llm.Request) iter.Seq2[llm.Event, error] {
	body, err := c.body(cfg, req, true)
	if err != nil {
		msg := llm.Message{StopReason: llm.StopError, Error: err.Error()}
		return func(yield func(llm.Event, error) bool) {
			yield(llm.Event{Type: llm.EventDone, Message: msg}, err)
		}
	}
	return transport.CallStream(ctx, cfg, req, c.path(cfg, true), c.headers(cfg), body, c.parseStream)
}

func (anthropicCodec) path(cfg transport.Settings, _ bool) string {
	return transport.JoinURL(cfg.BaseURL, "/v1/messages")
}

func (anthropicCodec) headers(cfg transport.Settings) map[string]string {
	return map[string]string{
		"x-api-key":         cfg.APIKey,
		"anthropic-version": "2023-06-01",
	}
}

func (anthropicCodec) body(cfg transport.Settings, req llm.Request, stream bool) ([]byte, error) {
	maxTokens := outputTokens(cfg.MaxTokens, req.MaxTokens)
	messages := anthropicMessages(cfg, req)
	markAnthropicCache(messages)
	payload := map[string]any{
		"model":      cfg.Model,
		"max_tokens": maxTokens,
		"messages":   messages,
	}
	if system := systemText(req.Messages); system != "" {
		payload["system"] = []any{map[string]any{
			"type":          "text",
			"text":          system,
			"cache_control": map[string]any{"type": "ephemeral"},
		}}
	}
	if len(req.Tools) > 0 {
		payload["tools"] = anthropicTools(req.Tools)
	}
	if transport.ThinkingOn(cfg, req) {
		budget := maxTokens / 2
		if budget > 4096 {
			budget = 4096
		}
		if budget < 1 {
			budget = 1
		}
		if budget >= maxTokens {
			maxTokens = budget + 1
			payload["max_tokens"] = maxTokens
		}
		payload["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
	}

	if stream {
		payload["stream"] = true
	}
	return json.Marshal(payload)
}

func anthropicMessages(cfg transport.Settings, req llm.Request) []any {
	var out []any
	messages := req.Messages
	for i := 0; i < len(messages); {
		msg := messages[i]
		if msg.IsToolResult() {
			var blocks []any
			for i < len(messages) && messages[i].IsToolResult() {
				for _, block := range messages[i].ToolResults() {
					blocks = append(blocks, anthropicToolResult(block))
				}
				i++
			}
			out = append(out, map[string]any{"role": "user", "content": blocks})
			continue
		}
		switch msg.Role {
		case llm.RoleUser:
			out = append(out, map[string]any{"role": "user", "content": anthropicUserBlocks(msg)})
		case llm.RoleAssistant:
			out = append(out, map[string]any{"role": "assistant", "content": anthropicAssistantBlocks(msg, true)})
		}
		i++
	}
	return out
}

func anthropicUserBlocks(msg llm.Turn) []any {
	var blocks []any
	for _, block := range msg.Content {
		switch block.Type {
		case llm.BlockText:
			blocks = append(blocks, map[string]any{"type": "text", "text": block.Text})
		case llm.BlockImage:
			if len(block.Data) == 0 {
				continue
			}
			blocks = append(blocks, anthropicImage(block.MediaType, block.Data))
		case llm.BlockToolResult:
			blocks = append(blocks, anthropicToolResult(block))
		}
	}
	if len(blocks) == 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": ""})
	}
	return blocks
}

func anthropicAssistantBlocks(msg llm.Turn, keepThinking bool) []any {
	var blocks []any
	for _, block := range msg.Content {
		switch block.Type {
		case llm.BlockThinking:
			if !keepThinking {
				continue
			}
			item := map[string]any{"type": "thinking", "thinking": block.Thinking}
			if block.Signature != "" {
				item["signature"] = block.Signature
			}
			blocks = append(blocks, item)
		case llm.BlockText:
			blocks = append(blocks, map[string]any{"type": "text", "text": block.Text})
		case llm.BlockToolUse:
			blocks = append(blocks, map[string]any{
				"type":  "tool_use",
				"id":    block.ID,
				"name":  block.Name,
				"input": transport.RawObject(block.Input),
			})
		}
	}
	if len(blocks) == 0 {
		blocks = append(blocks, map[string]any{"type": "text", "text": ""})
	}
	return blocks
}

func anthropicToolResult(block llm.ContentBlock) map[string]any {
	item := map[string]any{
		"type":        "tool_result",
		"tool_use_id": block.ToolUseID,
		"is_error":    block.IsError,
		"content":     anthropicResultContent(block),
	}
	return item
}

func anthropicResultContent(block llm.ContentBlock) any {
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
			parts = append(parts, anthropicImage(child.MediaType, child.Data))
		}
	}
	if !hasImage {
		return text
	}
	return parts
}

func anthropicImage(mediaType string, data []byte) map[string]any {
	if mediaType == "" {
		mediaType = "image/png"
	}
	return map[string]any{
		"type": "image",
		"source": map[string]any{
			"type":       "base64",
			"media_type": mediaType,
			"data":       base64.StdEncoding.EncodeToString(data),
		},
	}
}

func anthropicTools(tools []tools.Tool) []any {
	out := make([]any, 0, len(tools))
	for i, tool := range tools {
		item := map[string]any{
			"name":         tool.Name,
			"description":  tool.Description,
			"input_schema": transport.ToolSchema(tool),
		}
		if i == len(tools)-1 {
			item["cache_control"] = map[string]any{"type": "ephemeral"}
		}
		out = append(out, item)
	}
	return out
}

func markAnthropicCache(messages []any) {
	if len(messages) == 0 {
		return
	}
	last, ok := messages[len(messages)-1].(map[string]any)
	if !ok {
		return
	}
	blocks, ok := last["content"].([]any)
	if !ok || len(blocks) == 0 {
		return
	}
	block, ok := blocks[len(blocks)-1].(map[string]any)
	if !ok {
		return
	}
	block["cache_control"] = map[string]any{"type": "ephemeral"}
}

func (anthropicCodec) parseComplete(body []byte) (llm.Message, error) {
	var decoded struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Thinking  string          `json:"thinking"`
			Signature string          `json:"signature"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
		} `json:"content"`
		Usage struct {
			InputTokens              transport.FlexInt `json:"input_tokens"`
			OutputTokens             transport.FlexInt `json:"output_tokens"`
			CacheReadInputTokens     transport.FlexInt `json:"cache_read_input_tokens"`
			CacheCreationInputTokens transport.FlexInt `json:"cache_creation_input_tokens"`
		} `json:"usage"`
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
	msg := llm.Message{RawStopReason: decoded.StopReason, StopReason: mapAnthropicStop(decoded.StopReason)}
	for i, block := range decoded.Content {
		switch block.Type {
		case "thinking":
			msg.Content = append(msg.Content, llm.ContentBlock{Type: llm.BlockThinking, Thinking: block.Thinking, Signature: block.Signature})
		case "text":
			msg.Content = append(msg.Content, llm.ContentBlock{Type: llm.BlockText, Text: block.Text})
		case "tool_use":
			id := block.ID
			if id == "" {
				id = transport.NewID("toolu", i+1)
			}
			input := block.Input
			if len(input) > 0 && input[0] != '{' {
				encoded, _ := json.Marshal(json.RawMessage(input))
				input = encoded
			}
			msg.Content = append(msg.Content, llm.ContentBlock{Type: llm.BlockToolUse, ID: id, Name: block.Name, Input: input})
		}
	}
	msg.Usage = llm.Usage{
		Input:      uncachedInput(int(decoded.Usage.InputTokens), int(decoded.Usage.CacheReadInputTokens), int(decoded.Usage.CacheCreationInputTokens)),
		Output:     int(decoded.Usage.OutputTokens),
		CacheRead:  int(decoded.Usage.CacheReadInputTokens),
		CacheWrite: int(decoded.Usage.CacheCreationInputTokens),
	}
	return msg, nil
}

func uncachedInput(input, cacheRead, cacheWrite int) int {
	input -= cacheRead + cacheWrite
	if input < 0 {
		return 0
	}
	return input
}

func mapAnthropicStop(reason string) llm.StopReason {
	switch reason {
	case "end_turn", "":
		return llm.StopStop
	case "max_tokens":
		return llm.StopLength
	case "tool_use":
		return llm.StopToolUse
	default:
		return llm.StopError
	}
}

type anthBlock struct {
	kind      string
	text      strings.Builder
	thinking  strings.Builder
	signature strings.Builder
	id        string
	name      string
	input     strings.Builder
	initInput json.RawMessage
}

func (anthropicCodec) parseStream(r io.Reader, yield func(llm.Event) error) (llm.Message, error) {
	blocks := map[int]*anthBlock{}
	var order []int
	var stop string
	var usage llm.Usage
	sawStop := false
	err := transport.ReadSSE(r, func(_, data string) error {
		var event struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				Signature   string `json:"signature"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			ContentBlock struct {
				Type  string          `json:"type"`
				ID    string          `json:"id"`
				Name  string          `json:"name"`
				Input json.RawMessage `json:"input"`
			} `json:"content_block"`
			Message struct {
				Usage struct {
					InputTokens              transport.FlexInt `json:"input_tokens"`
					OutputTokens             transport.FlexInt `json:"output_tokens"`
					CacheReadInputTokens     transport.FlexInt `json:"cache_read_input_tokens"`
					CacheCreationInputTokens transport.FlexInt `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
			Usage struct {
				OutputTokens             transport.FlexInt `json:"output_tokens"`
				InputTokens              transport.FlexInt `json:"input_tokens"`
				CacheReadInputTokens     transport.FlexInt `json:"cache_read_input_tokens"`
				CacheCreationInputTokens transport.FlexInt `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(data), &event) != nil {
			return nil
		}
		switch event.Type {
		case "message_start":
			usage.Input = int(event.Message.Usage.InputTokens)
			usage.CacheRead = int(event.Message.Usage.CacheReadInputTokens)
			usage.CacheWrite = int(event.Message.Usage.CacheCreationInputTokens)
		case "content_block_start":
			block := &anthBlock{kind: event.ContentBlock.Type, id: event.ContentBlock.ID, name: event.ContentBlock.Name, initInput: event.ContentBlock.Input}
			blocks[event.Index] = block
			order = append(order, event.Index)
			if block.kind == "tool_use" {
				if err := yield(llm.Event{Type: llm.EventToolStart, Index: event.Index, ToolID: block.id, ToolName: block.name}); err != nil {
					return err
				}
			}
		case "content_block_delta":
			block := blocks[event.Index]
			if block == nil {
				return nil
			}
			switch event.Delta.Type {
			case "text_delta":
				block.text.WriteString(event.Delta.Text)
				return yield(llm.Event{Type: llm.EventTextDelta, Index: event.Index, Text: event.Delta.Text})
			case "thinking_delta":
				block.thinking.WriteString(event.Delta.Thinking)
				return yield(llm.Event{Type: llm.EventThinkingDelta, Index: event.Index, Text: event.Delta.Thinking})
			case "signature_delta":
				block.signature.WriteString(event.Delta.Signature)
			case "input_json_delta":
				block.input.WriteString(event.Delta.PartialJSON)
				return yield(llm.Event{Type: llm.EventToolDelta, Index: event.Index, Text: event.Delta.PartialJSON})
			}
		case "message_delta":
			if event.Delta.StopReason != "" {
				stop = event.Delta.StopReason
				sawStop = true
			}
			if event.Usage.OutputTokens != 0 {
				usage.Output = int(event.Usage.OutputTokens)
			}
			if event.Usage.InputTokens != 0 {
				usage.Input = int(event.Usage.InputTokens)
			}
			if event.Usage.CacheReadInputTokens != 0 {
				usage.CacheRead = int(event.Usage.CacheReadInputTokens)
			}
			if event.Usage.CacheCreationInputTokens != 0 {
				usage.CacheWrite = int(event.Usage.CacheCreationInputTokens)
			}
		case "message_stop":
			sawStop = true
		}
		return nil
	})
	if err != nil {
		return llm.Message{}, err
	}
	usage.Input = uncachedInput(usage.Input, usage.CacheRead, usage.CacheWrite)
	msg := llm.Message{RawStopReason: stop, StopReason: mapAnthropicStop(stop), Usage: usage}
	for _, index := range order {
		block := blocks[index]
		switch block.kind {
		case "thinking":
			msg.Content = append(msg.Content, llm.ContentBlock{Type: llm.BlockThinking, Thinking: block.thinking.String(), Signature: block.signature.String()})
		case "text":
			msg.Content = append(msg.Content, llm.ContentBlock{Type: llm.BlockText, Text: block.text.String()})
		case "tool_use":
			id := block.id
			if id == "" {
				id = transport.NewID("toolu", index+1)
			}
			input := json.RawMessage(block.input.String())
			if len(input) == 0 && len(block.initInput) > 0 {
				input = append(json.RawMessage(nil), block.initInput...)
			}
			msg.Content = append(msg.Content, llm.ContentBlock{Type: llm.BlockToolUse, ID: id, Name: block.name, Input: input})
		}
	}
	if !sawStop {
		msg.StopReason = llm.StopError
		msg.Error = "incomplete_stream"
	}
	return msg, nil
}
