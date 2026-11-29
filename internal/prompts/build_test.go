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
