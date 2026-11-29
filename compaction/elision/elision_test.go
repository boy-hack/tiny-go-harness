package elision

import (
	"context"
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/compaction"
	"github.com/boy-hack/tiny-go-harness/llm"
)

func TestElidesOldToolOutput(t *testing.T) {
	algo, err := compaction.Open(compaction.Elision)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Repeat("line\n", 40)
	history := []llm.Turn{compaction.TextTurn(llm.RoleSystem, "system")}
	for i := 0; i < 6; i++ {
		history = append(history, compaction.TextTurn(llm.RoleUser, "task"))
		history = append(history, toolResult("read_file", "1", old))
	}
	got, err := algo.Apply(context.Background(), compaction.Request{
		History: history,
		Window:  100,
		Summarize: func(_ context.Context, system, _ string, _ int) (string, string, error) {
			if !strings.Contains(system, "CURRENT:") {
				t.Fatalf("system = %s", system)
			}
			return "CURRENT: kept", "stop", nil
		},
	})
	if err != nil || !strings.Contains(got.Summary, "[conversation summary so far]") {
		t.Fatal(err, got.Summary)
	}
}

func toolResult(name, id, text string) llm.Turn {
	return llm.Turn{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockToolResult, Name: name, ToolUseID: id, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: text}}}}}
}
