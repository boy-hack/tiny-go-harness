package prompts

import (
	"sort"
	"strings"

	"github.com/boy-hack/tiny-go-harness/harness/skills"

	"github.com/boy-hack/tiny-go-harness/tools"
)

func BuildSystemPrompt(in Input) (string, error) {
	buf := strings.Builder{}
	if desc := strings.TrimSpace(in.Role.Description); desc != "" {
		buf.WriteString(desc)
		buf.WriteString("\n\n")
	}
	buf.WriteString(renderTools(in.Tools, in.Role.Tools))
	buf.WriteString(renderSkills(in.Skills))
	if inst := strings.TrimSpace(in.Role.Instruction); inst != "" {
		buf.WriteString("## instruction\n" + inst + "\n\n")
	}
	if rules := strings.TrimSpace(in.Role.Rules); rules != "" {
		buf.WriteString("## rules\n" + rules + "\n\n")
	}
	buf.WriteString("## current work directory\n<cwd>" + in.Cwd + "</cwd>")
	return strings.TrimSpace(buf.String()), nil
}

func renderTools(available []tools.Tool, preferredOrder []string) string {
	if len(available) == 0 {
		return ""
	}
	registered := map[string]tools.Tool{}
	var remaining []string
	for _, tool := range available {
		if _, exists := registered[tool.Name]; !exists {
			remaining = append(remaining, tool.Name)
		}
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
		if description := strings.TrimSpace(tool.Description); description != "" {
			b.WriteString(": ")
			b.WriteString(description)
		}
		b.WriteByte('\n')
	}
	for _, name := range preferredOrder {
		write(name)
	}
	var extras []string
	for _, name := range remaining {
		if !seen[name] {
			extras = append(extras, name)
		}
	}
	sort.Strings(extras)
	for _, name := range extras {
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
