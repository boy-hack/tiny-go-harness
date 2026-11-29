package prompts

import (
	"encoding/json"
	"strings"

	"github.com/boy-hack/tiny-go-harness/harness/skills"

	"github.com/boy-hack/tiny-go-harness/tools"
)

func BuildSystemPrompt(in Input) (string, error) {
	buf := strings.Builder{}
	buf.WriteString(in.Role.Description)
	buf.WriteByte('\n')
	buf.WriteString(renderTools(in.Tools))
	buf.WriteString(renderSkills(in.Skills))
	buf.WriteString("## instruction\n" + in.Role.Instruction + "\n")
	buf.WriteString("## current work directory\n<cwd>" + in.Cwd + "</cwd>")
	return strings.TrimSpace(buf.String()), nil
}

func schemaText(schema map[string]any) string {
	if len(schema) == 0 {
		return ""
	}
	data, err := json.Marshal(schema)
	if err != nil {
		return ""
	}
	return string(data)
}

func renderTools(available []tools.Tool) string {
	if len(available) == 0 {
		return ""
	}
	registered := map[string]tools.Tool{}
	for _, tool := range available {
		registered[tool.Name] = tool
	}
	seen := map[string]bool{}
	var b strings.Builder
	b.WriteString("<tools>\nAdditional tools may be available.\n")
	write := func(name string) {
		if seen[name] {
			return
		}
		tool, ok := registered[name]
		if !ok {
			return
		}
		seen[name] = true
		b.WriteString("- ")
		b.WriteString(name)
		b.WriteString(":")
		if description := strings.TrimSpace(tool.Description); description != "" {
			b.WriteString(description)
			b.WriteByte('\n')
		}

	}
	for name, _ := range registered {
		write(name)
	}
	b.WriteString("</tools>")
	return strings.TrimSpace(b.String()) + "\n\n"
}

func renderSkills(skills []skills.Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<skills>\nThe following skills provide specialized instructions for specific tasks.\nWhen a task matches a skill, call read_skill and follow its instructions. Ignore skills that do not match.\nResolve relative paths against the skill directory. Use absolute paths in tool calls.\n")
	b.WriteString("<available_skills>\n")
	for _, skill := range skills {
		name := strings.TrimSpace(skill.Name)
		if name == "" {
			continue
		}
		b.WriteString("- ")
		b.WriteString(name)
		if description := strings.TrimSpace(skill.Description); description != "" {
			b.WriteString(": ")
			b.WriteString(description)
		}
		b.WriteString("\n")

	}
	b.WriteString("</available_skills>\n")
	b.WriteString("</skills>\n")
	return strings.TrimSpace(b.String()) + "\n\n"
}
