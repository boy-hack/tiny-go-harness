package goal

import (
	"fmt"
	"strings"
	"time"
)

// Status is the lifecycle state of an objective. The harness, not the model,
// owns every transition.
type Status string

const (
	StatusActive   Status = "active"
	StatusPaused   Status = "paused"
	StatusComplete Status = "complete"
	StatusBlocked  Status = "blocked"
)

// Objective is the durable goal record. TokenBudget <= 0 means unlimited.
type Objective struct {
	ID          string
	Description string
	Status      Status
	TokenBudget int64
	TokensUsed  int64
	StartedAt   time.Time
	PausedAt    *time.Time
	PauseReason string
	LastFailure string
	BlockCount  int
}

// Snapshot renders a stable, prompt-injectable summary of the objective. The
// harness re-injects it every request so compaction cannot drop the goal.
func (o *Objective) Snapshot() string {
	budget := "unlimited"
	if o.TokenBudget > 0 {
		budget = fmt.Sprintf("%d", o.TokenBudget)
	}
	var b strings.Builder
	b.WriteString("## Goal\n")
	fmt.Fprintf(&b, "- id: %s\n", o.ID)
	fmt.Fprintf(&b, "- status: %s\n", o.Status)
	fmt.Fprintf(&b, "- description: %s\n", o.Description)
	fmt.Fprintf(&b, "- token budget: %s\n", budget)
	fmt.Fprintf(&b, "- tokens used: %d\n", o.TokensUsed)
	if o.PauseReason != "" {
		fmt.Fprintf(&b, "- pause reason: %s\n", o.PauseReason)
	}
	if o.LastFailure != "" {
		fmt.Fprintf(&b, "- last failure: %s\n", o.LastFailure)
	}
	if o.BlockCount > 0 {
		fmt.Fprintf(&b, "- consecutive failures: %d\n", o.BlockCount)
	}
	return b.String()
}
