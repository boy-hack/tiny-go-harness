package goal

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPrepareCreatesObjective(t *testing.T) {
	ctrl, err := NewController(nil, JudgeFunc(func(context.Context, Context) (TurnResult, error) {
		return TurnResult{Achieved: true}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	objective, err := ctrl.Prepare(context.Background(), "fix the failing test", 1000)
	if err != nil {
		t.Fatal(err)
	}
	if objective.ID == "" || objective.Description != "fix the failing test" {
		t.Fatalf("objective = %#v", objective)
	}
	if objective.Status != StatusActive || objective.TokenBudget != 1000 || objective.StartedAt.IsZero() {
		t.Fatalf("objective = %#v", objective)
	}
	if ctrl.Status() != StatusActive || !strings.Contains(ctrl.Snapshot(), "fix the failing test") {
		t.Fatalf("snapshot = %q", ctrl.Snapshot())
	}

	// Prepare is idempotent: the existing objective is returned unchanged.
	again, err := ctrl.Prepare(context.Background(), "ignored", 0)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != objective.ID {
		t.Fatalf("second prepare created a new objective: %#v", again)
	}
}

func TestEvaluateTurnCompletesAfterContinue(t *testing.T) {
	judge := &sequenceJudge{results: []TurnResult{
		{Achieved: false, Evidence: "tests still failing", FailureKey: "test-failure"},
		{Achieved: true, Evidence: "tests pass"},
	}}
	ctrl, err := NewController(nil, judge)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Prepare(context.Background(), "fix", 0); err != nil {
		t.Fatal(err)
	}

	first, err := ctrl.EvaluateTurn(context.Background(), Context{FinalText: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Action != ActionContinue || first.Feedback != "tests still failing" || first.FailureKey != "test-failure" {
		t.Fatalf("first decision = %#v", first)
	}

	second, err := ctrl.EvaluateTurn(context.Background(), Context{FinalText: "done again"})
	if err != nil {
		t.Fatal(err)
	}
	if second.Action != ActionComplete || second.Evidence != "tests pass" {
		t.Fatalf("second decision = %#v", second)
	}
	if ctrl.Status() != StatusComplete {
		t.Fatalf("status = %s", ctrl.Status())
	}
}

func TestEvaluateTurnBudgetExhausted(t *testing.T) {
	judge := &sequenceJudge{results: []TurnResult{{Achieved: true}}}
	ctrl, err := NewController(nil, judge)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Prepare(context.Background(), "fix", 10); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.RecordTokens(context.Background(), 10); err != nil {
		t.Fatal(err)
	}

	decision, err := ctrl.EvaluateTurn(context.Background(), Context{FinalText: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Action != ActionBudgetExhausted {
		t.Fatalf("decision = %#v", decision)
	}
	if judge.index != 0 {
		t.Fatalf("judge ran %d times, want 0 (budget must be checked first)", judge.index)
	}
	if !ctrl.OverBudget() {
		t.Fatal("OverBudget = false, want true")
	}
}

func TestEvaluateTurnBlockedAfterRepeatedFailures(t *testing.T) {
	ctrl, err := NewController(nil, JudgeFunc(func(context.Context, Context) (TurnResult, error) {
		return TurnResult{Achieved: false, Evidence: "retry", FailureKey: "same-failure"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Prepare(context.Background(), "fix", 0); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		decision, err := ctrl.EvaluateTurn(context.Background(), Context{FinalText: "done"})
		if err != nil {
			t.Fatal(err)
		}
		if decision.Action != ActionContinue {
			t.Fatalf("decision %d = %#v", i, decision)
		}
	}
	decision, err := ctrl.EvaluateTurn(context.Background(), Context{FinalText: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Action != ActionBlocked || decision.FailureKey != "same-failure" {
		t.Fatalf("decision = %#v", decision)
	}
	if ctrl.Status() != StatusBlocked {
		t.Fatalf("status = %s", ctrl.Status())
	}
}

func TestPauseAndResume(t *testing.T) {
	judge := &sequenceJudge{results: []TurnResult{{Achieved: true, Evidence: "pass"}}}
	ctrl, err := NewController(nil, judge)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Prepare(context.Background(), "fix", 0); err != nil {
		t.Fatal(err)
	}

	if err := ctrl.Pause(context.Background(), "operator paused"); err != nil {
		t.Fatal(err)
	}
	if ctrl.Status() != StatusPaused || ctrl.PauseReason() != "operator paused" {
		t.Fatalf("status = %s reason = %q", ctrl.Status(), ctrl.PauseReason())
	}
	decision, err := ctrl.EvaluateTurn(context.Background(), Context{FinalText: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Action != ActionPause {
		t.Fatalf("decision = %#v", decision)
	}
	if judge.index != 0 {
		t.Fatalf("judge ran %d times while paused", judge.index)
	}

	if err := ctrl.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ctrl.Status() != StatusActive || ctrl.PauseReason() != "" {
		t.Fatalf("status = %s reason = %q", ctrl.Status(), ctrl.PauseReason())
	}
	decision, err = ctrl.EvaluateTurn(context.Background(), Context{FinalText: "done"})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Action != ActionComplete {
		t.Fatalf("decision = %#v", decision)
	}
}

func TestPauseBeforePrepareFails(t *testing.T) {
	ctrl, err := NewController(nil, JudgeFunc(func(context.Context, Context) (TurnResult, error) {
		return TurnResult{Achieved: true}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := ctrl.Pause(context.Background(), "early"); err != ErrNoObjective {
		t.Fatalf("Pause error = %v, want ErrNoObjective", err)
	}
}

func TestMemoryStoreRoundTrip(t *testing.T) {
	store := NewMemoryStore()
	pausedAt := time.Now().Truncate(time.Second)
	want := &Objective{
		ID:          "goal_1",
		Description: "fix",
		Status:      StatusPaused,
		TokenBudget: 42,
		TokensUsed:  7,
		StartedAt:   time.Now().Truncate(time.Second),
		PausedAt:    &pausedAt,
		PauseReason: "operator",
		LastFailure: "x",
		BlockCount:  2,
	}
	if err := store.Save(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID || got.Status != want.Status || got.TokensUsed != want.TokensUsed {
		t.Fatalf("got = %#v", got)
	}
	if got.PausedAt == nil || !got.PausedAt.Equal(*want.PausedAt) {
		t.Fatalf("pausedAt = %#v", got.PausedAt)
	}
	got.PausedAt = nil
	want.PausedAt = nil
	if *got != *want {
		t.Fatalf("got = %#v want = %#v", got, want)
	}
}

type sequenceJudge struct {
	mu      sync.Mutex
	index   int
	results []TurnResult
}

func (j *sequenceJudge) Evaluate(_ context.Context, _ Context) (TurnResult, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.index < len(j.results) {
		result := j.results[j.index]
		j.index++
		return result, nil
	}
	return TurnResult{Achieved: true, Evidence: "default-achieved"}, nil
}
