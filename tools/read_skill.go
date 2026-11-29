package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// SkillReader loads one skill by its frontmatter name or directory name.
type SkillReader interface {
	Read(name string) (string, bool)
}

// ReadSkillTool returns the full SKILL.md for a named skill.
type ReadSkillTool struct {
	reader SkillReader
}

func NewReadSkillTool(reader SkillReader) *ReadSkillTool {
	return &ReadSkillTool{reader: reader}
}

func (t ReadSkillTool) Name() string {
	return "read_skill"
}

func (t ReadSkillTool) Definition() Tool {
	return Tool{
		Name:        t.Name(),
		Description: "Read the complete SKILL.md for a skill listed in the system prompt. Follow its instructions after loading it.",
		Parameters: ObjectSchema([]string{"name"}, map[string]Schema{
			"name": StringSchema("Skill name from its frontmatter or directory"),
		}),
	}
}

type readSkillArgs struct {
	Name string `json:"name"`
}

func (t ReadSkillTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	if t.reader == nil {
		return "", fmt.Errorf("skills are not enabled")
	}
	var input readSkillArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("invalid read_skill arguments: %w", err)
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return "", fmt.Errorf("name must not be empty")
	}
	content, ok := t.reader.Read(name)
	if !ok {
		return "", fmt.Errorf("skill %q not found", name)
	}
	return content, nil
}
