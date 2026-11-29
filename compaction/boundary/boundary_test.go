package boundary

import (
	"context"
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/compaction"
	"github.com/boy-hack/tiny-go-harness/llm"
)

func TestClearsOldResultsThenSummarizes(t *testing.T) {
	algo, err := compaction.Open(compaction.Boundary)
	if err != nil {
		t.Fatal(err)
	}
	history := []llm.Turn{compaction.TextTurn(llm.RoleSystem, "system")}
	for i := 0; i < 8; i++ {
		id := string(rune('a' + i))
		history = append(history, llm.Turn{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: id, Name: "read_file"}}})
		history = append(history, llm.Turn{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockToolResult, ToolUseID: id, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: strings.Repeat("body ", 1000)}}}}})
	}
	got, err := algo.Apply(context.Background(), compaction.Request{
		History: history,
		Window:  1000,
		Summarize: func(_ context.Context, system, user string, _ int) (string, string, error) {
			if !strings.Contains(system, "fresh context window") || !strings.Contains(user, clearedResult) {
				t.Fatalf("system = %s\nuser has cleared = %v", system, strings.Contains(user, clearedResult))
			}
			return "kept going", "stop", nil
		},
	})
	if err != nil || !strings.Contains(got.Summary, "continued from a previous conversation") {
		t.Fatal(err, got.Summary)
	}
}
