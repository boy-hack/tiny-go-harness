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

func dagRequestText(req llm.Request) string {
	var b strings.Builder
	for _, m := range req.Messages {
		b.WriteString(m.Text())
		b.WriteByte('\n')
	}
	return b.String()
}

func TestRunDAGSuiteSucceeds(t *testing.T) {
	var reviewCalls int
	provider := &dagScriptedProvider{step: func(count int, req llm.Request) llm.Message {
		blob := dagRequestText(req)
		switch {
		case strings.Contains(blob, "[review]"):
			reviewCalls++
			if reviewCalls == 1 {
				return dagToolUse("t-prove", "prove_end", map[string]any{
					"reason": "the validation command passes",
				})
			}
			return textMessage("reviewed", llm.Usage{})
		case strings.Contains(blob, "[concluding]"):
			return textMessage("concluded", llm.Usage{})
		}
		switch count {
		case 1:
			return dagToolUse("t1", "report_finding", map[string]any{
				"summary": "solved", "evidence": "reproducible",
			})
		case 2:
			return dagToolUse("t2", "request_review", map[string]any{"reason": "goal met"})
		default:
			return textMessage("stop exploring", llm.Usage{})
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
