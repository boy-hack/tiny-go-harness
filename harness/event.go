package harness

import (
	"time"

	"github.com/boy-hack/tiny-go-harness/llm"
)

type Event interface{ event() }

type AgentStart struct{}

func (AgentStart) event() {}

type AgentEnd struct {
	Messages []llm.Turn
	Cost     llm.Usage
	Error    error
}

func (AgentEnd) event() {}

// FinalResponse is the last assistant message immediately before AgentEnd.
// Text is empty when the run ends without a final assistant response.
type FinalResponse struct {
	Message llm.Message
	Text    string
}

func (FinalResponse) event() {}

type TurnStart struct{ Index int }

func (TurnStart) event() {}

type TurnEnd struct {
	Message llm.Message
	Results []llm.Turn
}

func (TurnEnd) event() {}

type MessageStart struct{ Message llm.Turn }

func (MessageStart) event() {}

type MessageUpdate struct {
	Delta llm.Event
}

func (MessageUpdate) event() {}

type MessageEnd struct{ Message llm.Message }

func (MessageEnd) event() {}

type LLMRetry struct {
	Provider string
	Attempt  int
	Max      int
	Delay    time.Duration
	Error    string
	Status   int
}

func (LLMRetry) event() {}

type ToolStart struct {
	ID   string
	Name string
	Args string
}

func (ToolStart) event() {}

type ToolEnd struct {
	ID       string
	Name     string
	Output   string
	IsError  bool
	Duration int64
}

func (ToolEnd) event() {}

type CompactStart struct{ Tokens int }

func (CompactStart) event() {}

type CompactEnd struct {
	Summary string
	Kept    int
}

func (CompactEnd) event() {}
