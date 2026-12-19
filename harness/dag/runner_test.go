package dag

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

type scriptedProvider struct {
	step  func(count int, req llm.Request) llm.Message
	count int
}

func (p *scriptedProvider) ID() string          { return "scripted" }
func (p *scriptedProvider) SupportsImage() bool { return false }
func (p *scriptedProvider) ModelLimits() (int, int) {
	return 4096, 128000
}
func (p *scriptedProvider) Stream(_ context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	p.count++
	msg := p.step(p.count, req)
	return func(yield func(llm.Event, error) bool) {
		yield(llm.Event{Type: llm.EventDone, Message: msg}, nil)
	}
}
func (p *scriptedProvider) Complete(_ context.Context, _ llm.Request) (llm.Message, error) {
	return llm.Message{StopReason: llm.StopStop}, nil
}

func textMsg(text string) llm.Message {
	return llm.Message{StopReason: llm.StopStop, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: text}}}
}

func toolUseMsg(id, name string, args map[string]any) llm.Message {
	raw, _ := json.Marshal(args)
	return llm.Message{StopReason: llm.StopStop, Content: []llm.ContentBlock{{
		Type: llm.BlockToolUse, ID: id, Name: name, Input: raw,
	}}}
}

func currentIDFrom(req llm.Request) string {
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

func toolResultID(req llm.Request) string {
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

func runToEnd(t *testing.T, p llm.Provider, cfg Config) RunEnd {
	t.Helper()
	r, err := NewRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var end RunEnd
	for ev := range r.Run(context.Background()) {
		if e, ok := ev.(RunEnd); ok {
			end = e
		}
	}
	return end
}

func TestRunnerFailsOnEmptyGraph(t *testing.T) {
	p := &scriptedProvider{step: func(int, llm.Request) llm.Message {
		return textMsg("no progress")
	}}
	end := runToEnd(t, p, Config{Provider: p, Goal: "solve the task"})
	if end.Success {
		t.Fatal("empty graph must not succeed")
	}
	if end.Error == nil {
		t.Fatal("expected a no-progress error")
	}
}

func TestRunnerProvesEnd(t *testing.T) {
	var reviewCalls int
	p := &scriptedProvider{step: func(count int, req llm.Request) llm.Message {
		blob := requestText(req)
		switch {
		case strings.Contains(blob, "[review]"):
			reviewCalls++
			if reviewCalls == 1 {
				return toolUseMsg("t-prove", "prove_end", map[string]any{"reason": "the expected result holds"})
			}
			return textMsg("reviewed")
		case strings.Contains(blob, "[concluding]"):
			return textMsg("concluded")
		}
		switch count {
		case 1:
			return toolUseMsg("t1", "report_finding", map[string]any{
				"summary": "solved", "evidence": "reproducible",
			})
		case 2:
			return toolUseMsg("t2", "request_review", map[string]any{"reason": "goal met"})
		default:
			return textMsg("stop exploring")
		}
	}}
	end := runToEnd(t, p, Config{Provider: p, Goal: "solve the task"})
	if !end.Success || end.Status != "done" {
		t.Fatalf("expected success, status=%s err=%v", end.Status, end.Error)
	}
}

func requestText(req llm.Request) string {
	var b strings.Builder
	for _, m := range req.Messages {
		b.WriteString(m.Text())
		b.WriteByte('\n')
	}
	return b.String()
}

func TestRunnerDecideExcludesMutatingWorkspaceTools(t *testing.T) {
	var decideTools []string
	p := &scriptedProvider{step: func(count int, req llm.Request) llm.Message {
		blob := requestText(req)
		if strings.Contains(blob, "You are the Decide agent") && !strings.Contains(blob, "[decide-converge]") && len(decideTools) == 0 {
			for _, tool := range req.Tools {
				decideTools = append(decideTools, tool.Name)
			}
		}
		return textMsg("done")
	}}
	workDir := t.TempDir()
	reg := tools.NewRegistry(
		tools.NewReadFileTool(workDir),
		tools.NewWriteFileTool(workDir),
		tools.NewEditFileTool(workDir),
		tools.NewBashTool(workDir),
	)
	_ = runToEnd(t, p, Config{Provider: p, Tools: reg, WorkDir: workDir, Goal: "test", MaxEmptyRounds: 1})
	hasRead := false
	for _, name := range decideTools {
		if name == "read_file" {
			hasRead = true
		}
		if name == "bash" || name == "write_file" || name == "edit_file" {
			t.Fatalf("PhaseDecide should not expose %q, tools=%v", name, decideTools)
		}
	}
	if !hasRead {
		t.Fatalf("PhaseDecide should retain read_file, tools=%v", decideTools)
	}
}

func TestRunnerWatermarkStartsConcluding(t *testing.T) {
	var sawConclude bool
	p := &scriptedProvider{step: func(_ int, req llm.Request) llm.Message {
		if strings.Contains(requestText(req), "[concluding]") {
			sawConclude = true
		}
		msg := textMsg("ok")
		msg.Usage.Input = 90_000
		return msg
	}}
	end := runToEnd(t, p, Config{
		Provider: p, Goal: "solve", ContextWindow: 100_000, MaxEmptyRounds: 1,
	})
	if !sawConclude {
		t.Fatal("high context watermark should enter the concluding beat")
	}
	if end.Success {
		t.Fatal("watermark alone is not success")
	}
}

func TestRunnerResumeSkipsPausedIntent(t *testing.T) {
	dir := t.TempDir()
	s := NewStore()
	begin := SeedBegin(s, "resume goal")
	SeedEnd(s, "expected")
	boot := SeedBootstrap(s, begin.LocalID)
	if err := s.MarkRunning(boot.LocalID); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteBootstrap(boot.LocalID); err != nil {
		t.Fatal(err)
	}
	paused := addIntent(t, s, "wait for schema", begin.LocalID, 8)
	if err := s.MarkRunning(paused.LocalID); err != nil {
		t.Fatal(err)
	}
	if err := s.ConcludeIntentChecked(paused.LocalID, ExecPaused, "schema missing"); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteYAML(dir); err != nil {
		t.Fatal(err)
	}

	var executed []string
	p := &scriptedProvider{step: func(_ int, req llm.Request) llm.Message {
		if id := currentIDFrom(req); id != "" && !strings.Contains(requestText(req), "You are the Decide agent") {
			executed = append(executed, id)
		}
		return textMsg("idle")
	}}
	end := runToEnd(t, p, Config{Provider: p, WorkDir: dir, Resume: true, MaxEmptyRounds: 1})
	if end.Success {
		t.Fatal("paused graph must not succeed by itself")
	}
	for _, id := range executed {
		if id == paused.LocalID {
			t.Fatal("paused intent was executed")
		}
	}
}
