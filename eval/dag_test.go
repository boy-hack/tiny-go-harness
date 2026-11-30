package eval

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/llm"
)

type dagScriptedProvider struct {
	step  func(count int, req llm.Request) llm.Message
	count int
}

func (p *dagScriptedProvider) ID() string          { return "dag-scripted" }
func (p *dagScriptedProvider) SupportsImage() bool { return false }
func (p *dagScriptedProvider) ModelLimits() (int, int) {
	return 4096, 128000
}
func (p *dagScriptedProvider) Stream(_ context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	p.count++
	msg := p.step(p.count, req)
	return func(yield func(llm.Event, error) bool) {
		yield(llm.Event{Type: llm.EventDone, Message: msg}, nil)
	}
}
func (p *dagScriptedProvider) Complete(_ context.Context, _ llm.Request) (llm.Message, error) {
	return llm.Message{StopReason: llm.StopStop}, nil
}

func dagToolUse(id, name string, args map[string]any) llm.Message {
	raw, _ := json.Marshal(args)
	return llm.Message{StopReason: llm.StopStop, Content: []llm.ContentBlock{{
		Type: llm.BlockToolUse, ID: id, Name: name, Input: raw,
	}}}
}

func dagCurrentID(req llm.Request) string {
	for _, m := range req.Messages {
		if m.Role == llm.RoleUser && !m.IsToolResult() {
			txt := m.Text()
			if i := strings.Index(txt, "Current node id:"); i >= 0 {
				return strings.TrimSpace(txt[i+len("Current node id:"):])
			}
		}
	}
	return ""
}

func dagToolResultID(req llm.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if !m.IsToolResult() {
			continue
		}
		for _, block := range m.Content {
			if block.Type != llm.BlockToolResult || len(block.Content) == 0 {
				continue
			}
			var parsed map[string]any
			if err := json.Unmarshal([]byte(block.Content[0].Text), &parsed); err != nil {
				continue
			}
			if id, _ := parsed["id"].(string); id != "" {
				return id
			}
		}
	}
	return ""
}

func TestRunDAGSuiteSucceeds(t *testing.T) {
	provider := &dagScriptedProvider{step: func(count int, req llm.Request) llm.Message {
		switch count {
		case 1:
			return dagToolUse("t1", "report_finding", map[string]any{
				"summary": "solved", "evidence": "reproducible", "intent_id": dagCurrentID(req),
			})
		case 2:
			return dagToolUse("t2", "prove_end", map[string]any{
				"reason": "done", "intent_id": dagToolResultID(req),
			})
		default:
			return textMessage("done", llm.Usage{})
		}
	}}
	runner := Runner{
		Model:       "dag-scripted",
		NewProvider: func() llm.Provider { return provider },
		WorkRoot:    t.TempDir(),
	}
	report := runner.RunDAGSuite(context.Background(), []TestCase{{
		ID:             "dag_case",
		Name:           "dag case",
		TaskPrompt:     "fix the bug",
		ValidateScript: "exit 0",
	}})
	if report.Passed != 1 || report.Failed != 0 {
		t.Fatalf("report = %#v", report)
	}
}

func TestRunDAGSuiteFailsWhenNotProved(t *testing.T) {
	provider := &dagScriptedProvider{step: func(int, llm.Request) llm.Message {
		return textMessage("no progress", llm.Usage{})
	}}
	runner := Runner{
		Model:       "dag-scripted",
		NewProvider: func() llm.Provider { return provider },
		WorkRoot:    t.TempDir(),
	}
	report := runner.RunDAGSuite(context.Background(), []TestCase{{
		ID:              "dag_case",
		Name:            "dag case",
		TaskPrompt:      "fix the bug",
		ValidateCommand: []string{"go", "test", "./..."},
	}})
	if report.Passed != 0 || report.Failed != 1 {
		t.Fatalf("report = %#v", report)
	}
	if report.Results[0].Passed {
		t.Fatal("case should not pass without prove_end")
	}
}
