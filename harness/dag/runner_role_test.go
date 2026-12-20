package dag

import (
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/llm"
)

func TestDefaultRoleTextsMatchConstants(t *testing.T) {
	got := DefaultRoleTexts()
	if got.Bootstrap != bootstrapRolePrompt || got.Decide != decideRolePrompt || got.Review != reviewPrompt {
		t.Fatal("default role texts drifted from the built-in prompts")
	}
}

func TestRunnerUsesRoleTexts(t *testing.T) {
	var seen strings.Builder
	p := &scriptedProvider{step: func(_ int, req llm.Request) llm.Message {
		seen.WriteString(requestText(req))
		return textMsg("stop")
	}}
	runToEnd(t, p, Config{
		Provider: p,
		Goal:     "solve the task",
		RoleTexts: RoleTexts{
			Bootstrap: "RSI_BOOTSTRAP_MARKER",
		},
	})
	if !strings.Contains(seen.String(), "RSI_BOOTSTRAP_MARKER") {
		t.Fatal("bootstrap role text was not used")
	}
}
