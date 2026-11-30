package prompts

import (
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/harness/skills"
	"github.com/boy-hack/tiny-go-harness/tools"
)

func TestBuildSystemPrompt(t *testing.T) {
	role, err := LoadRole("coder")
	if err != nil {
		t.Fatal(err)
	}
	registered := []tools.Tool{{
		Name:        "read_file",
		Description: "Read a file from the workspace.",
		Parameters: tools.ObjectSchema([]string{"path"}, map[string]tools.Schema{
			"path": tools.StringSchema(""),
		}),
	}}
	availableSkills := []skills.Skill{{
		Name:        "review",
		Description: "Review a focused code change.",
		Path:        "skills/review/SKILL.md",
	}}
	cwd := `C:\workspace\tiny-go-harness`
	buf, err := BuildSystemPrompt(Input{
		Role:   role,
		Tools:  registered,
		Skills: availableSkills,
		Cwd:    cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf, "## rules\n") || !strings.Contains(buf, "Keep changes inside the workspace.") {
		t.Fatalf("system prompt missing role rules:\n%s", buf)
	}
	if !strings.Contains(buf, "## instruction\n") {
		t.Fatalf("system prompt missing instruction:\n%s", buf)
	}
}

func TestBuildSystemPromptOmitsEmptySections(t *testing.T) {
	buf, err := BuildSystemPrompt(Input{
		Role: Role{Description: "Custom"},
		Cwd:  "/tmp",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf, "## instruction") || strings.Contains(buf, "## rules") {
		t.Fatalf("unexpected empty section headers:\n%s", buf)
	}
}

func TestRenderToolsIsDeterministic(t *testing.T) {
	input := []tools.Tool{
		{Name: "zeta", Description: "z"},
		{Name: "alpha", Description: "a"},
		{Name: "read_file", Description: "r"},
		{Name: "edit_file", Description: "e"},
	}
	first := renderTools(input, []string{"read_file", "edit_file"})
	for i := 0; i < 30; i++ {
		if got := renderTools(input, []string{"read_file", "edit_file"}); got != first {
			t.Fatalf("non-deterministic tool rendering:\nwant:\n%s\ngot:\n%s", first, got)
		}
	}
}
