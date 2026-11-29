package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"net/url"
	"strings"

	transport "github.com/boy-hack/tiny-go-harness/internal/llm"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const geminiBaseURL = "https://generativelanguage.googleapis.com/v1beta"

type Gemini struct {
	BaseURL    string
	APIKey     string
	Model      string
	HTTP       *http.Client
	MaxRetries int
}

func NewGeminiProvider(baseURL, apiKey, model string) Gemini {
	if baseURL == "" {
		baseURL = geminiBaseURL
	}
	return Gemini{BaseURL: baseURL, APIKey: apiKey, Model: model}
}

func (p Gemini) ID() string { return "gemini" }

func (p Gemini) SupportsImage() bool { return true }

func (p Gemini) ModelLimits() (int, int) {
	model := canonicalModel(p.Model)
	switch {
	case strings.HasPrefix(model, "gemini-3"), strings.HasPrefix(model, "gemini-2.5"):
		return 65536, 1000000
	default:
		return 8192, 1000000
	}
}

func (p Gemini) settings() transport.Settings {
	baseURL := p.BaseURL
	if baseURL == "" {
		baseURL = geminiBaseURL
	}
	return transport.Settings{
		ID: "gemini", Name: "Gemini",
		BaseURL: baseURL, APIKey: p.APIKey, Model: p.Model,
		HTTPClient: p.HTTP, MaxRetries: p.MaxRetries, MaxTokens: maxOutput(p.ModelLimits()),
	}
}

func (p Gemini) Complete(ctx context.Context, req llm.Request) (llm.Message, error) {
	return googleCodec{}.complete(ctx, p.settings(), req)
}

func (p Gemini) Stream(ctx context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	return googleCodec{}.stream(ctx, p.settings(), req)
}

type googleCodec struct{}

func (c googleCodec) complete(ctx context.Context, cfg transport.Settings, req llm.Request) (llm.Message, error) {
	body, err := c.body(cfg, req, false)
	if err != nil {
		return llm.Message{StopReason: llm.StopError, Error: err.Error()}, err
	}
	return transport.Call(ctx, cfg, req, c.path(cfg, false), c.headers(cfg), body, c.parseComplete)
}

func (c googleCodec) stream(ctx context.Context, cfg transport.Settings, req llm.Request) iter.Seq2[llm.Event, error] {
	body, err := c.body(cfg, req, true)
	if err != nil {
		msg := llm.Message{StopReason: llm.StopError, Error: err.Error()}
		return func(yield func(llm.Event, error) bool) {
			yield(llm.Event{Type: llm.EventDone, Message: msg}, err)
		}
	}
	return transport.CallStream(ctx, cfg, req, c.path(cfg, true), c.headers(cfg), body, c.parseStream)
}

func (googleCodec) path(cfg transport.Settings, stream bool) string {
	action := "generateContent"
	if stream {
		action = "streamGenerateContent"
	}
	target := transport.JoinURL(cfg.BaseURL, "/models/"+url.PathEscape(cfg.Model)+":"+action)
	if stream {
		target += "?alt=sse"
	}
	return target
}

func (googleCodec) headers(cfg transport.Settings) map[string]string {
	return map[string]string{"x-goog-api-key": cfg.APIKey}
}

func (googleCodec) body(cfg transport.Settings, req llm.Request, _ bool) ([]byte, error) {
	payload := map[string]any{"contents": googleContents(req)}
	if system := systemText(req.Messages); system != "" {
		payload["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": system}}}
	}
	if len(req.Tools) > 0 {
		decls := make([]any, 0, len(req.Tools))
		for _, tool := range req.Tools {
			decls = append(decls, map[string]any{
				"name":        tool.Name,
				"description": tool.Description,
				"parameters":  transport.ToolSchema(tool),
			})
		}
		payload["tools"] = []any{map[string]any{"functionDeclarations": decls}}
	}
	config := map[string]any{}
	if maxTokens := outputTokens(cfg.MaxTokens, req.MaxTokens); maxTokens > 0 {
		config["maxOutputTokens"] = maxTokens
	}
	if transport.ThinkingOn(cfg, req) {
		config["thinkingConfig"] = map[string]any{"includeThoughts": true}
	}
	if len(config) > 0 {
		payload["generationConfig"] = config
	}
	return json.Marshal(payload)
}

func googleContents(req llm.Request) []any {
	var out []any
	messages := req.Messages
	for i := 0; i < len(messages); {
		msg := messages[i]
		if (msg).IsToolResult() {
			var parts []any
			for i < len(messages) && (messages[i]).IsToolResult() {
				for _, block := range messages[i].ToolResults() {
					name := block.Name
					if name == "" {
						name = transport.ToolNameByID(req.Messages, block.ToolUseID)
					}
					response := map[string]any{"output": resultText(block)}
					if block.IsError {
						response["is_error"] = true
					}
					parts = append(parts, map[string]any{
						"functionResponse": map[string]any{"name": name, "response": response},
					})
				}
				i++
			}
			out = append(out, map[string]any{"role": "user", "parts": parts})
			continue
		}
		switch msg.Role {
		case llm.RoleUser:
			out = append(out, map[string]any{"role": "user", "parts": googleUserParts(msg)})
		case llm.RoleAssistant:
			out = append(out, map[string]any{"role": "model", "parts": googleModelParts(msg)})
		}
		i++
	}
	return out
}

func googleUserParts(msg llm.Turn) []any {
	var parts []any
	for _, block := range msg.Content {
		switch block.Type {
		case llm.BlockText:
			parts = append(parts, map[string]any{"text": block.Text})
		case llm.BlockImage:
			if len(block.Data) == 0 {
				continue
			}
			mediaType := block.MediaType
			if mediaType == "" {
				mediaType = "image/png"
			}
			parts = append(parts, map[string]any{
				"inlineData": map[string]any{
					"mimeType": mediaType,
					"data":     base64.StdEncoding.EncodeToString(block.Data),
				},
			})
		}
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	return parts
}

func googleModelParts(msg llm.Turn) []any {
	var parts []any
	for _, block := range msg.Content {
		switch block.Type {
		case llm.BlockText:
			parts = append(parts, map[string]any{"text": block.Text})
		case llm.BlockThinking:
			item := map[string]any{"thought": true, "text": block.Thinking}
			if block.Signature != "" {
				item["thoughtSignature"] = block.Signature
			}
			parts = append(parts, item)
		case llm.BlockToolUse:
			call := map[string]any{
				"functionCall": map[string]any{
					"name": block.Name,
					"args": transport.RawObject(block.Input),
					"id":   block.ID,
				},
			}
			if block.ThoughtSignature != "" {
				call["thoughtSignature"] = block.ThoughtSignature
			}
			parts = append(parts, call)
		}
	}
	if len(parts) == 0 {
		parts = append(parts, map[string]any{"text": ""})
	}
	return parts
}

type googleResponse struct {
	Candidates []struct {
		FinishReason string `json:"finishReason"`
		Content      struct {
			Parts []googlePart `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount        transport.FlexInt `json:"promptTokenCount"`
		CandidatesTokenCount    transport.FlexInt `json:"candidatesTokenCount"`
		CachedContentTokenCount transport.FlexInt `json:"cachedContentTokenCount"`
		ThoughtsTokenCount      transport.FlexInt `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type googlePart struct {
	Text             string `json:"text"`
	Thought          bool   `json:"thought"`
	ThoughtSignature string `json:"thoughtSignature"`
	FunctionCall     *struct {
		Name string         `json:"name"`
		ID   string         `json:"id"`
		Args map[string]any `json:"args"`
	} `json:"functionCall"`
}

func (googleCodec) parseComplete(body []byte) (llm.Message, error) {
	var decoded googleResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return llm.Message{}, err
	}
	return decodeGoogle(decoded)
}

func decodeGoogle(decoded googleResponse) (llm.Message, error) {
	if decoded.Error != nil && decoded.Error.Message != "" {
		return llm.Message{StopReason: llm.StopError, Error: decoded.Error.Message}, nil
	}
	msg := llm.Message{}
	if len(decoded.Candidates) > 0 {
		candidate := decoded.Candidates[0]
		msg.RawStopReason = candidate.FinishReason
		msg.StopReason = mapGoogleStop(candidate.FinishReason)
		for i, part := range candidate.Content.Parts {
			msg.Content = append(msg.Content, googleBlock(part, i)...)
		}
	}
	input, cacheRead := transport.DisjointPrompt(int(decoded.UsageMetadata.PromptTokenCount), int(decoded.UsageMetadata.CachedContentTokenCount))
	msg.Usage = llm.Usage{
		Input:     input,
		Output:    int(decoded.UsageMetadata.CandidatesTokenCount) + int(decoded.UsageMetadata.ThoughtsTokenCount),
		CacheRead: cacheRead,
		Reasoning: int(decoded.UsageMetadata.ThoughtsTokenCount),
	}
	return msg, nil
}

func googleBlock(part googlePart, index int) []llm.ContentBlock {
	if part.FunctionCall != nil {
		raw, _ := json.Marshal(part.FunctionCall.Args)
		id := part.FunctionCall.ID
		if id == "" {
			id = transport.NewID(part.FunctionCall.Name, index+1)
		}
		return []llm.ContentBlock{{
			Type:             llm.BlockToolUse,
			ID:               id,
			Name:             part.FunctionCall.Name,
			Input:            raw,
			ThoughtSignature: part.ThoughtSignature,
		}}
	}
	if part.Thought {
		return []llm.ContentBlock{{Type: llm.BlockThinking, Thinking: part.Text, Signature: part.ThoughtSignature}}
	}
	if part.Text != "" {
		return []llm.ContentBlock{{Type: llm.BlockText, Text: part.Text}}
	}
	return nil
}

func mapGoogleStop(reason string) llm.StopReason {
	switch reason {
	case "STOP", "":
		return llm.StopStop
	case "MAX_TOKENS":
		return llm.StopLength
	default:
		return llm.StopError
	}
}

func (googleCodec) parseStream(r io.Reader, yield func(llm.Event) error) (llm.Message, error) {
	var parts []googlePart
	var finish string
	var meta googleResponse
	sawFinish := false
	err := transport.ReadSSE(r, func(_, data string) error {
		if data == "" {
			return nil
		}
		var chunk googleResponse
		if json.Unmarshal([]byte(data), &chunk) != nil {
			return nil
		}
		if chunk.Error != nil {
			meta.Error = chunk.Error
		}
		if chunk.UsageMetadata.PromptTokenCount != 0 || chunk.UsageMetadata.CandidatesTokenCount != 0 || chunk.UsageMetadata.CachedContentTokenCount != 0 || chunk.UsageMetadata.ThoughtsTokenCount != 0 {
			meta.UsageMetadata = chunk.UsageMetadata
		}
		if len(chunk.Candidates) == 0 {
			return nil
		}
		candidate := chunk.Candidates[0]
		if candidate.FinishReason != "" {
			finish = candidate.FinishReason
			sawFinish = true
		}
		for _, part := range candidate.Content.Parts {
			index := len(parts)
			parts = append(parts, part)
			if part.FunctionCall != nil {
				id := part.FunctionCall.ID
				if id == "" {
					id = transport.NewID(part.FunctionCall.Name, index+1)
				}
				if err := yield(llm.Event{Type: llm.EventToolStart, Index: index, ToolID: id, ToolName: part.FunctionCall.Name}); err != nil {
					return err
				}
				raw, _ := json.Marshal(part.FunctionCall.Args)
				if err := yield(llm.Event{Type: llm.EventToolDelta, Index: index, Text: string(raw)}); err != nil {
					return err
				}
				continue
			}
			if part.Thought && part.Text != "" {
				if err := yield(llm.Event{Type: llm.EventThinkingDelta, Text: part.Text}); err != nil {
					return err
				}
				continue
			}
			if part.Text != "" {
				if err := yield(llm.Event{Type: llm.EventTextDelta, Text: part.Text}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return llm.Message{}, err
	}
	msg := llm.Message{RawStopReason: finish, StopReason: mapGoogleStop(finish)}
	if meta.Error != nil && meta.Error.Message != "" {
		msg.StopReason = llm.StopError
		msg.Error = meta.Error.Message
	}
	for i, part := range parts {
		msg.Content = append(msg.Content, googleBlock(part, i)...)
	}
	input, cacheRead := transport.DisjointPrompt(int(meta.UsageMetadata.PromptTokenCount), int(meta.UsageMetadata.CachedContentTokenCount))
	msg.Usage = llm.Usage{
		Input:     input,
		Output:    int(meta.UsageMetadata.CandidatesTokenCount) + int(meta.UsageMetadata.ThoughtsTokenCount),
		CacheRead: cacheRead,
		Reasoning: int(meta.UsageMetadata.ThoughtsTokenCount),
	}
	if !sawFinish && msg.StopReason != llm.StopToolUse {
		msg.StopReason = llm.StopError
		msg.Error = "incomplete_stream"
	}
	return msg, nil
}
