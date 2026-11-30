package prompts

import (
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
	t.Log(buf)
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
