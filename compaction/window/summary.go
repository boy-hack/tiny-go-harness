package window

import (
	"fmt"
	"strings"

	_ "embed"

	"github.com/boy-hack/tiny-go-harness/compaction"
)

//go:embed summary.toml
var summaryFile string

// Prompt is one compaction instruction set.
type Prompt struct {
	System string
	First  string
	Update string
}

func loadSummary() (Prompt, error) {
	fields, err := compaction.Fields(summaryFile)
	if err != nil {
		return Prompt{}, fmt.Errorf("parse summary prompt: %w", err)
	}
	out := Prompt{System: fields["system"], First: fields["first"], Update: fields["update"]}
	if strings.TrimSpace(out.System) == "" || strings.TrimSpace(out.First) == "" || strings.TrimSpace(out.Update) == "" {
		return Prompt{}, fmt.Errorf("summary prompt is incomplete")
	}
	return out, nil
}

// systemPrompt is the system instruction for a compaction request.
func systemPrompt() (string, error) {
	prompt, err := loadSummary()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(prompt.System), nil
}

// userPrompt selects the first-summary or update-summary instruction. A
// non-empty previous summary means this compaction continues an older one.
func userPrompt(previous string) (string, error) {
	prompt, err := loadSummary()
	if err != nil {
		return "", err
	}
	previous = strings.TrimSpace(previous)
	if previous == "" {
		return strings.TrimSpace(prompt.First), nil
	}
	return "<previous-summary>\n" + previous + "\n</previous-summary>\n\n" + strings.TrimSpace(prompt.Update), nil
}
