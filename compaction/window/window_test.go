package window

import (
	"context"
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/compaction"
	"github.com/boy-hack/tiny-go-harness/llm"
)

func TestSummaryPromptFoldsPrevious(t *testing.T) {
	first, err := userPrompt("")
	if err != nil || !strings.Contains(first, "## Goal") || strings.Contains(first, "<previous-summary>") {
		t.Fatal(first, err)
	}
	updated, err := userPrompt("old goal")
	if err != nil || !strings.Contains(updated, "<previous-summary>") || !strings.Contains(updated, "PRESERVE") {
		t.Fatal(updated, err)
	}
}

func TestWindowSummarizesOldSpan(t *testing.T) {
	algo, err := compaction.Open(compaction.Window)
	if err != nil {
		t.Fatal(err)
	}
	history := []llm.Turn{compaction.TextTurn(llm.RoleSystem, "system"), compaction.TextTurn(llm.RoleUser, strings.Repeat("old ", 30000))}
	got, err := algo.Apply(context.Background(), compaction.Request{
		History: history,
		Window:  compaction.ReserveTokens + 5,
		Summarize: func(_ context.Context, _, user string, _ int) (string, string, error) {
			if !strings.Contains(user, "## Goal") {
				t.Fatalf("summary request = %s", user)
			}
			return "kept", "stop", nil
		},
	})
	if err != nil || !strings.Contains(got.Summary, "<summary>") || !strings.Contains(got.Summary, "kept") {
		t.Fatal(err, got.Summary)
	}
}

func TestWindowPreservesSystemHeadOnlyAndSupportsLastPromptTokens(t *testing.T) {
	algo, err := compaction.Open(compaction.Window)
	if err != nil {
		t.Fatal(err)
	}
	// History without a leading system turn should not duplicate history[0].
	history := []llm.Turn{
		compaction.TextTurn(llm.RoleUser, strings.Repeat("first ", 12000)),
		compaction.TextTurn(llm.RoleAssistant, strings.Repeat("reply ", 12000)),
		compaction.TextTurn(llm.RoleUser, "latest"),
	}
	got, err := algo.Apply(context.Background(), compaction.Request{
		History:          history,
		Window:           compaction.ReserveTokens + 1000,
		LastPromptTokens: compaction.ReserveTokens + 5000,
		Summarize: func(_ context.Context, _, _ string, _ int) (string, string, error) {
			return "condensed", "stop", nil
		},
	})
	if err != nil || !got.Changed {
		t.Fatalf("got = %#v, err = %v", got, err)
	}
	if got.History[0].Role != llm.RoleUser || !strings.Contains(got.History[0].Text(), "<summary>") {
		t.Fatalf("expected summary as first turn when no system turn exists, got %#v", got.History[0])
	}
}
