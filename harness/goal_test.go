package harness

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/boy-hack/tiny-go-harness/harness/goal"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

func TestRunGoalCompletes(t *testing.T) {
	ctrl, err := goal.NewController(nil, scriptedGoalJudge(goal.TurnResult{Achieved: true, Evidence: "tests pass"}))
	if err != nil {
		t.Fatal(err)
	}
	model := &scripted{messages: []llm.Message{
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), WorkDir: t.TempDir(), Goal: ctrl}, "fix the bug")
	if err != nil {
		t.Fatal(err)
	}
	var completed bool
	var runErr error
	for event := range agent.Run(context.Background()) {
		switch event := event.(type) {
		case GoalCompleted:
			completed = true
			if event.Evidence != "tests pass" {
				t.Fatalf("evidence = %q", event.Evidence)
			}
		case AgentEnd:
			runErr = event.Error
		}
	}
	if !completed || runErr != nil {
		t.Fatalf("completed = %v err = %v", completed, runErr)
	}
	if ctrl.Status() != goal.StatusComplete {
		t.Fatalf("status = %s", ctrl.Status())
	}
}

func TestRunGoalContinuesThenCompletes(t *testing.T) {
	ctrl, err := goal.NewController(nil, scriptedGoalJudge(
		goal.TurnResult{Achieved: false, Evidence: "tests still failing", FailureKey: "test-failure"},
		goal.TurnResult{Achieved: true, Evidence: "tests pass"},
	))
	if err != nil {
		t.Fatal(err)
	}
	model := &scripted{messages: []llm.Message{
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "first try"}}, StopReason: llm.StopStop},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "second try"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), WorkDir: t.TempDir(), Goal: ctrl}, "fix the bug")
	if err != nil {
		t.Fatal(err)
	}
	var continuation, completed bool
	for event := range agent.Run(context.Background()) {
		switch event := event.(type) {
		case GoalContinuation:
			continuation = true
			if event.Feedback != "tests still failing" {
				t.Fatalf("feedback = %q", event.Feedback)
			}
		case GoalCompleted:
			completed = true
		}
	}
	if !continuation || !completed {
		t.Fatalf("continuation = %v completed = %v", continuation, completed)
	}
	foundFeedback := false
	for _, turn := range agent.History() {
		if turn.Role == llm.RoleUser && strings.Contains(turn.Text(), "tests still failing") {
			foundFeedback = true
		}
	}
	if !foundFeedback {
		t.Fatalf("feedback not injected into history: %#v", agent.History())
	}
}

func TestRunGoalInjectsSnapshotEveryRequest(t *testing.T) {
	ctrl, err := goal.NewController(nil, scriptedGoalJudge(goal.TurnResult{Achieved: true}))
	if err != nil {
		t.Fatal(err)
	}
	model := &scripted{messages: []llm.Message{
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), WorkDir: t.TempDir(), Goal: ctrl}, "fix the bug")
	if err != nil {
		t.Fatal(err)
	}
	for range agent.Run(context.Background()) {
	}
	if len(model.requests) == 0 {
		t.Fatal("no requests recorded")
	}
	messages := model.requests[0].Messages
	last := messages[len(messages)-1]
	if len(messages) < 2 || last.Role != llm.RoleUser || !strings.Contains(last.Text(), "## Goal") {
		t.Fatalf("snapshot not appended at tail: %#v", messages)
	}
}

func TestRunGoalBudgetExhausted(t *testing.T) {
	ctrl, err := goal.NewController(nil, scriptedGoalJudge(goal.TurnResult{Achieved: true}))
	if err != nil {
		t.Fatal(err)
	}
	model := &scripted{messages: []llm.Message{{
		Content:    []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}},
		StopReason: llm.StopStop,
		Usage:      llm.Usage{Input: 2},
	}}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), WorkDir: t.TempDir(), Goal: ctrl, GoalTokenBudget: 1}, "fix")
	if err != nil {
		t.Fatal(err)
	}
	var exhausted bool
	var runErr error
	for event := range agent.Run(context.Background()) {
		switch event := event.(type) {
		case GoalBudgetExhausted:
			exhausted = true
		case AgentEnd:
			runErr = event.Error
		}
	}
	if !exhausted || !errors.Is(runErr, goal.ErrBudgetExhausted) {
		t.Fatalf("exhausted = %v err = %v", exhausted, runErr)
	}
}

func TestRunGoalPausedBeforeRun(t *testing.T) {
	ctrl, err := goal.NewController(nil, scriptedGoalJudge(goal.TurnResult{Achieved: true}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.Prepare(context.Background(), "fix", 0); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.Pause(context.Background(), "operator paused"); err != nil {
		t.Fatal(err)
	}
	model := &scripted{messages: []llm.Message{{StopReason: llm.StopStop}}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), WorkDir: t.TempDir(), Goal: ctrl}, "fix")
	if err != nil {
		t.Fatal(err)
	}
	var paused bool
	for event := range agent.Run(context.Background()) {
		if event, ok := event.(GoalPaused); ok {
			paused = true
			if event.Reason != "operator paused" {
				t.Fatalf("reason = %q", event.Reason)
			}
		}
	}
	if !paused {
		t.Fatal("GoalPaused was not emitted")
	}
	if len(model.requests) != 0 {
		t.Fatalf("model called %d times for a paused goal", len(model.requests))
	}
}

func scriptedGoalJudge(results ...goal.TurnResult) goal.Judge {
	var mu sync.Mutex
	index := 0
	return goal.JudgeFunc(func(_ context.Context, _ goal.Context) (goal.TurnResult, error) {
		mu.Lock()
		defer mu.Unlock()
		if index < len(results) {
			result := results[index]
			index++
			return result, nil
		}
		return goal.TurnResult{Achieved: true, Evidence: "default-achieved"}, nil
	})
}
