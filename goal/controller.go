package goal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	ErrNoObjective     = errors.New("goal: no active objective")
	ErrAlreadyComplete = errors.New("goal: objective already finished")
	ErrBudgetExhausted = errors.New("goal: token budget exhausted")
	ErrBlocked         = errors.New("goal: blocked after repeated failures")
)

// Action is the harness instruction returned from a turn evaluation.
type Action string

const (
	ActionContinue        Action = "continue"
	ActionComplete        Action = "complete"
	ActionPause           Action = "pause"
	ActionBlocked         Action = "blocked"
	ActionBudgetExhausted Action = "budget_exhausted"
)

// Decision tells the harness what to do after evaluating one candidate answer.
type Decision struct {
	Action     Action
	Feedback   string
	Evidence   string
	FailureKey string
}

// Controller owns the objective state machine. It is safe for concurrent use
// so an operator can pause or resume while the harness is running.
type Controller struct {
	store          Store
	judge          Judge
	blockThreshold int

	mu      sync.Mutex
	loaded  bool
	current *Objective
}

// NewController builds a controller. The judge is required; the store defaults
// to an in-memory store.
func NewController(store Store, judge Judge) (*Controller, error) {
	if judge == nil {
		return nil, errors.New("goal: judge is required")
	}
	if store == nil {
		store = NewMemoryStore()
	}
	return &Controller{store: store, judge: judge, blockThreshold: 3}, nil
}

// BlockThreshold returns how many consecutive identical failures block the goal.
func (c *Controller) BlockThreshold() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blockThreshold
}

// SetBlockThreshold sets the consecutive-failure threshold. Values below one
// are clamped to one.
func (c *Controller) SetBlockThreshold(threshold int) {
	if threshold < 1 {
		threshold = 1
	}
	c.mu.Lock()
	c.blockThreshold = threshold
	c.mu.Unlock()
}

// Prepare loads the persisted objective or, when none exists, creates one from
// description and budget. It is idempotent: an existing objective is returned
// unchanged.
func (c *Controller) Prepare(ctx context.Context, description string, budget int64) (*Objective, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureLoaded(ctx); err != nil {
		return nil, err
	}
	if c.current != nil {
		return c.cloneCurrent(), nil
	}
	now := time.Now()
	objective := &Objective{
		ID:          fmt.Sprintf("goal_%d", now.UnixNano()),
		Description: strings.TrimSpace(description),
		Status:      StatusActive,
		TokenBudget: budget,
		StartedAt:   now,
	}
	if err := c.store.Save(ctx, objective); err != nil {
		return nil, err
	}
	c.current = objective
	if err := c.store.AppendEvent(ctx, Event{ObjectiveID: objective.ID, Kind: "started"}); err != nil {
		return nil, err
	}
	return c.cloneCurrent(), nil
}

// EvaluateTurn runs the candidate answer through the state machine and persists
// any transition. The harness calls it only when the model produced a final
// answer with no pending tool calls.
func (c *Controller) EvaluateTurn(ctx context.Context, in Context) (Decision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureLoaded(ctx); err != nil {
		return Decision{}, err
	}
	if c.current == nil {
		return Decision{}, ErrNoObjective
	}
	switch c.current.Status {
	case StatusComplete:
		return Decision{Action: ActionComplete}, nil
	case StatusPaused:
		return Decision{Action: ActionPause}, nil
	case StatusBlocked:
		return Decision{Action: ActionBlocked}, nil
	}
	if c.current.TokenBudget > 0 && c.current.TokensUsed >= c.current.TokenBudget {
		if err := c.store.AppendEvent(ctx, Event{ObjectiveID: c.current.ID, Kind: "budget_exhausted"}); err != nil {
			return Decision{}, err
		}
		return Decision{Action: ActionBudgetExhausted}, nil
	}
	in.Objective = c.cloneCurrent()
	in.TokensUsed = c.current.TokensUsed
	result, err := c.judge.Evaluate(ctx, in)
	if err != nil {
		return Decision{}, err
	}
	if result.Achieved {
		c.current.Status = StatusComplete
		c.current.LastFailure = ""
		c.current.BlockCount = 0
		if err := c.saveLocked(ctx, "completed", result.Evidence); err != nil {
			return Decision{}, err
		}
		return Decision{Action: ActionComplete, Evidence: result.Evidence}, nil
	}
	c.trackFailureLocked(result.FailureKey)
	if c.current.BlockCount >= c.blockThreshold {
		c.current.Status = StatusBlocked
		if err := c.saveLocked(ctx, "blocked", c.current.LastFailure); err != nil {
			return Decision{}, err
		}
		return Decision{Action: ActionBlocked, FailureKey: c.current.LastFailure, Evidence: result.Evidence}, nil
	}
	if err := c.store.Save(ctx, c.current); err != nil {
		return Decision{}, err
	}
	return Decision{Action: ActionContinue, Feedback: result.Evidence, FailureKey: result.FailureKey}, nil
}

// RecordTokens accumulates model token usage against the objective budget.
func (c *Controller) RecordTokens(ctx context.Context, tokens int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureLoaded(ctx); err != nil {
		return err
	}
	if c.current == nil || tokens <= 0 {
		return nil
	}
	c.current.TokensUsed += tokens
	return c.store.Save(ctx, c.current)
}

// Pause marks an active objective paused. Only an explicit operator request may
// pause a goal; the model cannot request its own pause.
func (c *Controller) Pause(ctx context.Context, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureLoaded(ctx); err != nil {
		return err
	}
	if c.current == nil {
		return ErrNoObjective
	}
	if c.current.Status == StatusComplete || c.current.Status == StatusBlocked {
		return ErrAlreadyComplete
	}
	if c.current.Status == StatusPaused {
		return nil
	}
	now := time.Now()
	c.current.Status = StatusPaused
	c.current.PausedAt = &now
	c.current.PauseReason = reason
	return c.saveLocked(ctx, "paused", reason)
}

// Resume marks a paused objective active again.
func (c *Controller) Resume(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ensureLoaded(ctx); err != nil {
		return err
	}
	if c.current == nil {
		return ErrNoObjective
	}
	if c.current.Status == StatusComplete || c.current.Status == StatusBlocked {
		return ErrAlreadyComplete
	}
	if c.current.Status == StatusActive {
		return nil
	}
	c.current.Status = StatusActive
	c.current.PausedAt = nil
	c.current.PauseReason = ""
	return c.saveLocked(ctx, "resumed", "")
}

// Current returns a copy of the cached objective, or nil when none is loaded.
func (c *Controller) Current() *Objective {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cloneCurrent()
}

// Snapshot renders the current objective for prompt injection. It returns ""
// before any objective is prepared.
func (c *Controller) Snapshot() string {
	objective := c.Current()
	if objective == nil {
		return ""
	}
	return objective.Snapshot()
}

// Status returns the cached objective status, or "" when none is loaded.
func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current == nil {
		return ""
	}
	return c.current.Status
}

// TokensUsed returns the accumulated token count for the current objective.
func (c *Controller) TokensUsed() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current == nil {
		return 0
	}
	return c.current.TokensUsed
}

// Budget returns the current objective token budget, or zero when unlimited.
func (c *Controller) Budget() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current == nil {
		return 0
	}
	return c.current.TokenBudget
}

// PauseReason returns the reason an objective was paused, if any.
func (c *Controller) PauseReason() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current == nil {
		return ""
	}
	return c.current.PauseReason
}

// OverBudget reports whether the current objective has a positive budget that is
// already spent.
func (c *Controller) OverBudget() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.current == nil {
		return false
	}
	return c.current.TokenBudget > 0 && c.current.TokensUsed >= c.current.TokenBudget
}

func (c *Controller) ensureLoaded(ctx context.Context) error {
	if c.loaded {
		return nil
	}
	objective, err := c.store.Load(ctx)
	if err != nil {
		return err
	}
	c.current = objective
	c.loaded = true
	return nil
}

func (c *Controller) saveLocked(ctx context.Context, kind, message string) error {
	if err := c.store.Save(ctx, c.current); err != nil {
		return err
	}
	return c.store.AppendEvent(ctx, Event{ObjectiveID: c.current.ID, Kind: kind, Message: message})
}

func (c *Controller) trackFailureLocked(failureKey string) {
	failureKey = strings.TrimSpace(failureKey)
	if failureKey == "" {
		failureKey = "unverified"
	}
	if failureKey == c.current.LastFailure {
		c.current.BlockCount++
	} else {
		c.current.LastFailure = failureKey
		c.current.BlockCount = 1
	}
}

func (c *Controller) cloneCurrent() *Objective {
	return cloneObjective(c.current)
}
