package eval

import (
	"context"
	"encoding/json"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/boy-hack/tiny-go-harness/llm"
)

func TestRunSuiteCollectsOutcomeUsageAndRecovery(t *testing.T) {
	model := &scriptedProvider{messages: []llm.Message{
		toolCall("unknown", "{}"),
		textMessage("done", llm.Usage{Input: 3, Output: 1}),
	}}
	model.messages[0].Usage = llm.Usage{Input: 5, Output: 2}
	runner := Runner{
		Model:       "scripted",
		NewProvider: func() llm.Provider { return model },
		WorkRoot:    t.TempDir(),
	}
	report := runner.RunSuite(context.Background(), []TestCase{{
		ID: "metrics", Name: "metrics", TaskPrompt: "do the task",
		Files:          []File{{Path: "input.txt", Content: "fixture"}},
		ValidateScript: "exit 0",
	}})
	if report.Passed != 1 || report.Failed != 0 || len(report.Results) != 1 {
		t.Fatalf("report = %#v", report)
	}
	result := report.Results[0]
	if result.Turns != 2 || result.ToolCalls != 1 || result.ToolFailures != 1 {
		t.Fatalf("counts = %#v", result)
	}
	if result.Usage.Input != 8 || result.Usage.Output != 3 || result.Usage.Total != 11 {
		t.Fatalf("usage = %#v", result.Usage)
	}
	if len(result.Tools) != 1 || result.Tools[0].Name != "unknown" || result.Tools[0].Failures != 1 {
		t.Fatalf("tools = %#v", result.Tools)
	}
	if result.Recovery.Turns != 1 || result.Recovery.Tokens != 4 {
		t.Fatalf("recovery = %#v", result.Recovery)
	}
	if result.WorkDir != "" || result.Stage != "passed" || result.ValidationMs < 0 {
		t.Fatalf("result = %#v", result)
	}
	if model.requests[0].Messages[0].Role != llm.RoleSystem || len(model.requests) != 2 {
		t.Fatalf("requests = %#v", model.requests)
	}
}

func TestRunSuiteKeepsFailedWorkspaceAndContinues(t *testing.T) {
	runner := Runner{
		NewProvider: func() llm.Provider {
			return &scriptedProvider{messages: []llm.Message{textMessage("done", llm.Usage{})}}
		},
		WorkRoot: t.TempDir(),
	}
	cases := []TestCase{
		{ID: "failed", TaskPrompt: "fail", ValidateScript: "exit 1"},
		{ID: "passed", TaskPrompt: "pass", ValidateScript: "exit 0"},
	}
	report := runner.RunSuite(context.Background(), cases)
	if report.Passed != 1 || report.Failed != 1 || len(report.Results) != 2 {
		t.Fatalf("report = %#v", report)
	}
	failed := report.Results[0]
	if failed.Stage != "validation" || !strings.Contains(failed.Error, "exit status 1") {
		t.Fatalf("failure = %#v", failed)
	}
	if failed.WorkDir == "" {
		t.Fatal("failed workspace was not retained")
	}
	if _, err := os.Stat(failed.WorkDir); err != nil {
		t.Fatalf("workspace: %v", err)
	}
}

func TestRejectsUnsafeCaseAndFixture(t *testing.T) {
	runner := Runner{NewProvider: func() llm.Provider { return &scriptedProvider{} }}
	result := runner.runTest(context.Background(), TestCase{ID: "../escape", TaskPrompt: "task", ValidateScript: "exit 0"})
	if result.Error == "" {
		t.Fatal("unsafe case ID was accepted")
	}
	result = runner.runTest(context.Background(), TestCase{
		ID: "safe", TaskPrompt: "task", ValidateScript: "exit 0",
		Files: []File{{Path: "../escape", Content: "no"}},
	})
	if !strings.Contains(result.Error, "escapes workspace") {
		t.Fatalf("unsafe fixture result = %#v", result)
	}
}

func TestWriteReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "report.json")
	if err := WriteReport(path, SuiteReport{Model: "model", Total: 1, Passed: 1, PassRate: 1}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report SuiteReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Model != "model" || report.Passed != 1 {
		t.Fatalf("report = %#v", report)
	}
}

func textMessage(text string, usage llm.Usage) llm.Message {
	return llm.Message{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: text}}, StopReason: llm.StopStop, Usage: usage}
}

func toolCall(name, arguments string) llm.Message {
	return llm.Message{
		Content:    []llm.ContentBlock{{Type: llm.BlockToolUse, ID: "call-1", Name: name, Input: json.RawMessage(arguments)}},
		StopReason: llm.StopToolUse,
	}
}

type scriptedProvider struct {
	mu       sync.Mutex
	messages []llm.Message
	requests []llm.Request
}

func (p *scriptedProvider) ID() string          { return "scripted" }
func (p *scriptedProvider) SupportsImage() bool { return false }
func (p *scriptedProvider) ModelLimits() (int, int) {
	return 4096, 128000
}
func (p *scriptedProvider) Complete(context.Context, llm.Request) (llm.Message, error) {
	return llm.Message{}, nil
}
func (p *scriptedProvider) Stream(_ context.Context, request llm.Request) iter.Seq2[llm.Event, error] {
	p.mu.Lock()
	p.requests = append(p.requests, request)
	message := p.messages[len(p.requests)-1]
	p.mu.Unlock()
	return func(yield func(llm.Event, error) bool) {
		yield(llm.Event{Type: llm.EventDone, Message: message}, nil)
	}
}
