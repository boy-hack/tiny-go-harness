package provider

import (
	"strings"

	"github.com/boy-hack/tiny-go-harness/llm"
)

func canonicalModel(model string) string {
	model = strings.ToLower(strings.TrimSpace(model))
	if index := strings.LastIndex(model, "/"); index >= 0 {
		model = model[index+1:]
	}
	return model
}

func outputTokens(defaultMax int, requested int) int {
	if requested > 0 {
		return requested
	}
	return defaultMax
}

func systemText(turns []llm.Turn) string {
	var parts []string
	for _, turn := range turns {
		if turn.Role == llm.RoleSystem && turn.Text() != "" {
			parts = append(parts, turn.Text())
		}
	}
	return strings.Join(parts, "\n\n")
}
