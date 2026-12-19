package dag

import (
	"time"

	"github.com/boy-hack/tiny-go-harness/harness"
)

// Event is a DAG runner lifecycle event.
type Event interface{ event() }

// Seeded reports the graph seeded with begin, end, and bootstrap nodes.
type Seeded struct {
	BeginID     string
	EndID       string
	BootstrapID string
	Run         RunState
}

func (Seeded) event() {}

// PhaseStarted marks the start of a Bootstrap, Execute, or Decide phase.
type PhaseStarted struct {
	Phase string
	Node  *Node
	Run   RunState
}

func (PhaseStarted) event() {}

// PhaseEnded marks the end of a phase.
type PhaseEnded struct {
	Phase string
	Node  *Node
	Final string
	Run   RunState
}

func (PhaseEnded) event() {}

// GraphUpdated is emitted after every graph mutation, mirroring the live
// snapshot generation.
type GraphUpdated struct {
	Run RunState
}

func (GraphUpdated) event() {}

// AgentEvent forwards an underlying harness event from the current phase.
type AgentEvent struct {
	Phase string
	Event harness.Event
}

func (AgentEvent) event() {}

// RunEnd is the terminal event. Success is true only when the end node was
// proved by a finding.
type RunEnd struct {
	Success bool
	// Status is done, exhausted, timeout, canceled, or error.
	Status     string
	Goal       string
	Summary    string
	HTMLPath   string
	Error      error
	StartedAt  time.Time
	FinishedAt time.Time
	Run        RunState
}

func (RunEnd) event() {}
