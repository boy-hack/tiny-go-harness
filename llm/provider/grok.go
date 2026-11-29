package provider

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"strings"

	"github.com/boy-hack/tiny-go-harness/tools"

	transport "github.com/boy-hack/tiny-go-harness/internal/llm"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const grokBaseURL = "https://api.x.ai/v1"

type Grok struct {
	BaseURL    string
	APIKey     string
	Model      string
	HTTP       *http.Client
	MaxRetries int
}

func NewGrokProvider(baseURL, apiKey, model string) Grok {
	if baseURL == "" {
		baseURL = grokBaseURL
	}
	return Grok{BaseURL: baseURL, APIKey: apiKey, Model: model}
}

func (p Grok) ID() string { return "grok" }

func (p Grok) SupportsImage() bool { return true }

func (p Grok) ModelLimits() (int, int) {
	model := canonicalModel(p.Model)
	if strings.HasPrefix(model, "grok-4") {
		return 131072, 256000
	}
	return 16384, 131072
}

func (p Grok) settings() transport.Settings {
	baseURL := p.BaseURL
	if baseURL == "" {
		baseURL = grokBaseURL
	}
	return transport.Settings{
		ID: "grok", Name: "Grok",
		BaseURL: baseURL, APIKey: p.APIKey, Model: p.Model,
		HTTPClient: p.HTTP, MaxRetries: p.MaxRetries, MaxTokens: maxOutput(p.ModelLimits()),
	}
}

func (p Grok) Complete(ctx context.Context, req llm.Request) (llm.Message, error) {
	cfg := p.settings()
	body, err := grokBody(cfg, req, false)
	if err != nil {
		return llm.Message{StopReason: llm.StopError, Error: err.Error()}, err
	}
	return transport.Call(ctx, cfg, req, grokPath(cfg), grokHeaders(cfg), body, parseGrokComplete)
}

func (p Grok) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	cfg := p.settings()
	body, err := grokBody(cfg, req, true)
	if err != nil {
		msg := llm.Message{StopReason: llm.StopError, Error: err.Error()}
		return func(yield func(llm.Event, error) bool) {
			yield(llm.Event{Type: llm.EventDone, Message: msg}, err)
		}
	}
	return transport.CallStream(ctx, cfg, req, grokPath(cfg), grokHeaders(cfg), body, parseGrokStream)
}

func grokPath(cfg transport.Settings) string {
	return transport.JoinURL(cfg.BaseURL, "/responses")
}

func grokHeaders(cfg transport.Settings) map[string]string {
	return map[string]string{"Authorization": "Bearer " + cfg.APIKey}
}

func grokBody(cfg transport.Settings, req llm.Request, stream bool) ([]byte, error) {
	payload := map[string]any{
		"model": cfg.Model,
		"input": responsesInput(req),
		"store": false,
	}
	if system := systemText(req.Messages); system != "" {
		payload["instructions"] = system
	}
	if len(req.Tools) > 0 {
		payload["tools"] = responsesTools(req.Tools)
	}
	if maxTokens := outputTokens(cfg.MaxTokens, req.MaxTokens); maxTokens > 0 {
		payload["max_output_tokens"] = maxTokens
	}
	if transport.ThinkingOn(cfg, req) {
		effort := req.ReasoningEffort
		if effort == "" {
			effort = llm.EffortMedium
		}
		payload["reasoning"] = map[string]any{"effort": string(effort), "summary": "auto"}
	}
	payload["include"] = []string{"reasoning.encrypted_content"}
	if stream {
		payload["stream"] = true
	}
	return json.Marshal(payload)
}
func responsesInput(req llm.Request) []any {
	var out []any
	for _, msg := range req.Messages {
		if msg.IsToolResult() {
			for _, block := range msg.ToolResults() {
				out = append(out, map[string]any{
					"type":    "function_call_output",
					"call_id": block.ToolUseID,
					"output":  resultText(block),
				})
			}
			continue
		}
		switch msg.Role {
		case llm.RoleUser:
			out = append(out, map[string]any{"role": "user", "content": responsesUserContent(msg)})
		case llm.RoleAssistant:
			if msg.Thinking() != "" || thinkingSignature(msg) != "" {
				item := map[string]any{"type": "reasoning"}
				if msg.Thinking() != "" {
					item["summary"] = []any{map[string]any{"type": "summary_text", "text": msg.Thinking()}}
				}
				if signature := thinkingSignature(msg); signature != "" {
					item["encrypted_content"] = signature
				}
				out = append(out, item)
			}
			if msg.Text() != "" {
				out = append(out, map[string]any{
					"type":    "message",
					"role":    "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": msg.Text()}},
				})
			}
			for _, call := range msg.ToolUses() {
				out = append(out, map[string]any{
					"type":      "function_call",
					"call_id":   call.ID,
					"name":      call.Name,
					"arguments": transport.RawArguments(call.Input),
				})
			}
		}
	}
	return out
}

func thinkingSignature(msg llm.Turn) string {
	for _, block := range msg.Content {
		if block.Type == llm.BlockThinking && block.Signature != "" {
			return block.Signature
		}
	}
	return ""
}

func resultText(block llm.ContentBlock) string {
	var text string
	for _, child := range block.Content {
		if child.Type == llm.BlockText {
			text += child.Text
		}
	}
	return text
}

func responsesUserContent(msg llm.Turn) []any {
	var parts []any
	for _, block := range msg.Content {
		switch block.Type {
		case llm.BlockText:
			parts = append(parts, map[string]any{"type": "input_text", "text": block.Text})
		case llm.BlockImage:
			if len(block.Data) == 0 {
				continue
			}
			parts = append(parts, map[string]any{"type": "input_image", "image_url": transport.DataURI(block.MediaType, block.Data)})
		}
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"type": "input_text", "text": ""})
	}
	return parts
}

func responsesTools(tools []tools.Tool) []any {
	out := make([]any, 0, len(tools))
	for _, tool := range tools {
		out = append(out, map[string]any{
			"type":        "function",
			"name":        tool.Name,
			"description": tool.Description,
			"parameters":  transport.ToolSchema(tool),
		})
	}
	return out
}

type responsesPayload struct {
	Status            string `json:"status"`
	IncompleteDetails struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []struct {
		Type             string          `json:"type"`
		Role             string          `json:"role"`
		Content          json.RawMessage `json:"content"`
		CallID           string          `json:"call_id"`
		Name             string          `json:"name"`
		Arguments        string          `json:"arguments"`
		EncryptedContent string          `json:"encrypted_content"`
		Summary          []struct {
			Text string `json:"text"`
		} `json:"summary"`
	} `json:"output"`
	Usage struct {
		InputTokens        transport.FlexInt `json:"input_tokens"`
		OutputTokens       transport.FlexInt `json:"output_tokens"`
		InputTokensDetails struct {
			CachedTokens transport.FlexInt `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		OutputTokensDetails struct {
			ReasoningTokens transport.FlexInt `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func parseGrokComplete(body []byte) (llm.Message, error) {
	var decoded responsesPayload
	if err := json.Unmarshal(body, &decoded); err != nil {
		return llm.Message{}, err
	}
	return decodeResponses(decoded)
}

func decodeResponses(decoded responsesPayload) (llm.Message, error) {
	if decoded.Error != nil && decoded.Error.Message != "" {
		return llm.Message{StopReason: llm.StopError, Error: decoded.Error.Message}, nil
	}
	msg := llm.Message{RawStopReason: decoded.Status, StopReason: mapResponsesStop(decoded.Status, decoded.IncompleteDetails.Reason)}
	if decoded.IncompleteDetails.Reason != "" {
		msg.RawStopReason = decoded.IncompleteDetails.Reason
	}
	var thinking strings.Builder
	var signature string
	for i, item := range decoded.Output {
		switch item.Type {
		case "reasoning":
			for _, summary := range item.Summary {
				if thinking.Len() > 0 {
					thinking.WriteByte('\n')
				}
				thinking.WriteString(summary.Text)
			}
			if item.EncryptedContent != "" {
				signature = item.EncryptedContent
			}
		case "message":
			if text := contentText(item.Content); text != "" {
				msg.Content = append(msg.Content, llm.ContentBlock{Type: llm.BlockText, Text: text})
			}
		case "function_call":
			id := item.CallID
			if id == "" {
				id = transport.NewID("call", i+1)
			}
			msg.Content = append(msg.Content, llm.ContentBlock{
				Type:  llm.BlockToolUse,
				ID:    id,
				Name:  item.Name,
				Input: json.RawMessage(item.Arguments),
			})
		}
	}
	if thinking.Len() > 0 || signature != "" {
		msg.Content = append([]llm.ContentBlock{{Type: llm.BlockThinking, Thinking: thinking.String(), Signature: signature}}, msg.Content...)
	}
	input, cacheRead := transport.DisjointPrompt(int(decoded.Usage.InputTokens), int(decoded.Usage.InputTokensDetails.CachedTokens))
	msg.Usage = llm.Usage{
		Input:     input,
		Output:    int(decoded.Usage.OutputTokens),
		CacheRead: cacheRead,
		Reasoning: int(decoded.Usage.OutputTokensDetails.ReasoningTokens),
	}
	return msg, nil
}

func mapResponsesStop(status, incomplete string) llm.StopReason {
	switch status {
	case "completed", "":
		return llm.StopStop
	case "incomplete":
		if incomplete == "max_output_tokens" {
			return llm.StopLength
		}
		return llm.StopError
	default:
		return llm.StopError
	}
}

func parseGrokStream(r io.Reader, yield func(llm.Event) error) (llm.Message, error) {
	var final *responsesPayload
	var sawTerminal bool
	err := transport.ReadSSE(r, func(event, data string) error {
		if data == "" || data == "[DONE]" {
			return nil
		}
		var envelope struct {
			Type     string          `json:"type"`
			Delta    string          `json:"delta"`
			Response json.RawMessage `json:"response"`
		}
		if json.Unmarshal([]byte(data), &envelope) != nil {
			return nil
		}
		kind := envelope.Type
		if kind == "" {
			kind = event
		}
		switch kind {
		case "response.output_text.delta":
			return yield(llm.Event{Type: llm.EventTextDelta, Text: envelope.Delta})
		case "response.function_call_arguments.delta":
			return yield(llm.Event{Type: llm.EventToolDelta, Text: envelope.Delta})
		case "response.completed", "response.incomplete", "response.failed":
			sawTerminal = true
			if len(envelope.Response) > 0 {
				var parsed responsesPayload
				if json.Unmarshal(envelope.Response, &parsed) == nil {
					final = &parsed
				}
			}
		}
		return nil
	})
	if err != nil {
		return llm.Message{}, err
	}
	if final != nil {
		return decodeResponses(*final)
	}
	if !sawTerminal {
		return llm.Message{StopReason: llm.StopError, Error: "incomplete_stream"}, nil
	}
	return llm.Message{StopReason: llm.StopError, Error: "incomplete_stream"}, nil
}
