package harness

import (
	"time"

	"github.com/boy-hack/tiny-go-harness/harness/goal"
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

// LoopDetected reports that the model repeated the same tool call multiple
// times and the harness injected a self-correction hint.
type LoopDetected struct {
	Tool  string
	Args  string
	Count int
}

func (LoopDetected) event() {}

// GoalUpdate reports the objective status at the start of a goal-driven run.
type GoalUpdate struct {
	Status   goal.Status
	Snapshot string
}

func (GoalUpdate) event() {}

// GoalContinuation reports that the verifier did not accept the candidate
// answer and the harness will continue with Feedback.
type GoalContinuation struct {
	Status   goal.Status
	Feedback string
	Failure  string
	Snapshot string
}

func (GoalContinuation) event() {}

// GoalCompleted reports that the verifier accepted the answer.
type GoalCompleted struct {
	Evidence string
	Snapshot string
}

func (GoalCompleted) event() {}

// GoalPaused reports that the run stopped because the objective was paused.
type GoalPaused struct {
	Reason   string
	Snapshot string
}

func (GoalPaused) event() {}

// GoalBlocked reports that the run stopped after repeated identical failures.
type GoalBlocked struct {
	Failure  string
	Snapshot string
}

func (GoalBlocked) event() {}

// GoalBudgetExhausted reports that the objective token budget was spent.
type GoalBudgetExhausted struct {
	Budget   int64
	Used     int64
	Snapshot string
}

func (GoalBudgetExhausted) event() {}
