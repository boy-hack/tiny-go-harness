package boundary

import (
	"fmt"
	"strings"

	_ "embed"

	"github.com/boy-hack/tiny-go-harness/compaction"
)

//go:embed summary.toml
var summaryFile string

func systemPrompt() (string, error) {
	fields, err := compaction.Fields(summaryFile)
	if err != nil {
		return "", fmt.Errorf("parse summary prompt: %w", err)
	}
	text := strings.TrimSpace(fields["system"])
	if text == "" {
		return "", fmt.Errorf("summary prompt is incomplete")
	}
	return text, nil
}
