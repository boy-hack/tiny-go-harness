package llm

import (
	"encoding/json"
	"github.com/boy-hack/tiny-go-harness/tools"
)

type StopReason string

const (
	StopStop    StopReason = "stop"
	StopLength  StopReason = "length"
	StopToolUse StopReason = "toolUse"
	StopError   StopReason = "error"
	StopAborted StopReason = "aborted"
)

// Usage is token consumption on a model response. Input does not include cache tokens.
type Usage struct {
	Input      int
	Output     int
	CacheRead  int
	CacheWrite int
	Reasoning  int
}

// Turn is one input transcript item. It has a role and content, nothing else.
type Turn struct {
	Role    Role
	Content []ContentBlock
}

func (t Turn) Text() string                { return textOf(t.Content) }
func (t Turn) Thinking() string            { return thinkingOf(t.Content) }
func (t Turn) ToolUses() []ContentBlock    { return toolUsesOf(t.Content) }
func (t Turn) ToolResults() []ContentBlock { return toolResultsOf(t.Content) }

func (t Turn) IsToolResult() bool {
	if len(t.Content) == 0 {
		return false
	}
	for _, block := range t.Content {
		if block.Type != BlockToolResult {
			return false
		}
	}
	return true
}

// Message is only the model response. Stop reason and token usage live here, not on input.
type Message struct {
	Content       []ContentBlock
	StopReason    StopReason
	Usage         Usage
	Error         string
	RawStopReason string
}

func (m Message) Text() string                { return textOf(m.Content) }
func (m Message) Thinking() string            { return thinkingOf(m.Content) }
func (m Message) ToolUses() []ContentBlock    { return toolUsesOf(m.Content) }
func (m Message) ToolResults() []ContentBlock { return toolResultsOf(m.Content) }

// ToolCalls converts tool-use blocks into calls the engine can execute.
func (m Message) ToolCalls() []tools.ToolCall {
	uses := m.ToolUses()
	if len(uses) == 0 {
		return nil
	}
	out := make([]tools.ToolCall, 0, len(uses))
	for _, block := range uses {
		raw := block.Input
		if len(raw) == 0 {
			raw = json.RawMessage("{}")
		}
		out = append(out, tools.ToolCall{
			ID:             block.ID,
			Name:           block.Name,
			Arguments:      append(json.RawMessage(nil), raw...),
			ArgumentsError: block.ArgumentsError,
		})
	}
	return out
}
