package transport

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

var errStopYield = errors.New("stop yield")

func finalize(msg llm.Message) llm.Message {
	normalizeToolArguments(&msg)
	if len(msg.ToolUses()) > 0 && (msg.StopReason == "" || msg.StopReason == llm.StopStop) {
		msg.StopReason = llm.StopToolUse
	}
	if msg.StopReason == "" {
		msg.StopReason = llm.StopStop
	}
	if msg.StopReason == llm.StopStop && msg.Text() == "" && msg.Thinking() == "" && len(msg.ToolUses()) == 0 {
		msg.StopReason = llm.StopError
		msg.Error = "empty response"
	}
	return msg
}

func normalizeToolArguments(msg *llm.Message) {
	for i, block := range msg.Content {
		if block.Type != llm.BlockToolUse {
			continue
		}
		if len(block.Input) == 0 {
			msg.Content[i].ArgumentsError = "tool arguments were empty"
			continue
		}
		if !json.Valid(block.Input) || !isJSONObject(block.Input) {
			msg.Content[i].ArgumentsError = "tool arguments were not a JSON object: " + string(block.Input)
			msg.Content[i].Input = nil
		}
	}
}

func isJSONObject(raw json.RawMessage) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	_, ok := value.(map[string]any)
	return ok
}

func failureMessage(err error) llm.Message {
	reason := llm.StopError
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		reason = llm.StopAborted
	}
	return llm.Message{StopReason: reason, Error: err.Error()}
}

func ToolSchema(tool tools.Tool) map[string]any {
	if tool.Parameters.Empty() {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	data, err := json.Marshal(tool.Parameters)
	if err != nil {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	var out map[string]any
	if json.Unmarshal(data, &out) != nil || len(out) == 0 {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	return out
}

func DataURI(mediaType string, data []byte) string {
	if mediaType == "" {
		mediaType = "image/png"
	}
	return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func RawObject(raw json.RawMessage) any {
	if len(raw) == 0 || !json.Valid(raw) {
		return map[string]any{}
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return map[string]any{}
	}
	if _, ok := value.(map[string]any); !ok {
		return map[string]any{}
	}
	return value
}

func RawArguments(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

func ToolNameByID(messages []llm.Turn, id string) string {
	for _, msg := range messages {
		for _, block := range msg.Content {
			if block.Type == llm.BlockToolUse && block.ID == id && block.Name != "" {
				return block.Name
			}
		}
	}
	if id != "" {
		return id
	}
	return "tool"
}

func DisjointPrompt(prompt, cached int) (input, cacheRead int) {
	if cached < 0 {
		cached = 0
	}
	if cached > prompt {
		cached = prompt
	}
	return prompt - cached, cached
}

func ThinkingOn(cfg Settings, req llm.Request) bool {
	return req.Thinking || cfg.Thinking
}

func NewID(prefix string, n int) string {
	if prefix == "" {
		prefix = "call"
	}
	return fmt.Sprintf("%s_%d", prefix, n)
}

func JoinURL(base, path string) string {
	base = strings.TrimRight(base, "/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return base + path
}
