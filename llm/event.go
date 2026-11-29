package llm

import (
	"time"

	"github.com/boy-hack/tiny-go-harness/tools"
)

type EventType string

const (
	EventTextDelta     EventType = "text_delta"
	EventThinkingDelta EventType = "thinking_delta"
	EventToolStart     EventType = "tool_start"
	EventToolDelta     EventType = "tool_delta"
	EventDone          EventType = "done"
)

// Effort is a requested reasoning effort. Providers map it onto their wire values.
type Effort string

const (
	EffortLow    Effort = "low"
	EffortMedium Effort = "medium"
	EffortHigh   Effort = "high"
	EffortXHigh  Effort = "xhigh"
	EffortMax    Effort = "max"
	EffortUltra  Effort = "ultra"
)

// Event is one normalized stream item. Done carries the assembled response.
type Event struct {
	Type     EventType
	Index    int
	Text     string
	ToolID   string
	ToolName string
	Message  Message
}

// RetryInfo describes a failed request before the next retry. Error contains
// the provider or transport error, never request headers or bodies.
type RetryInfo struct {
	Provider string
	Attempt  int
	Max      int
	Delay    time.Duration
	Error    string
	Status   int
}

// Request is one model call. Messages contain the system prompt and input turns.
type Request struct {
	Messages        []Turn
	Tools           []tools.Tool
	MaxTokens       int
	Thinking        bool
	ReasoningEffort Effort
	OnRetry         func(RetryInfo)
}
