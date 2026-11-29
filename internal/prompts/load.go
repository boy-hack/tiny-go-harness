package prompts

import (
	"embed"
	"fmt"
	"strings"

	"github.com/boy-hack/tiny-go-harness/harness/skills"
	"github.com/boy-hack/tiny-go-harness/tools"
)

//go:embed roles/*.toml
var files embed.FS

// Role is one roles/<name>.toml file. The file name, not this Name field, is
// the identity used to load it.
type Role struct {
	Name        string
	Description string
	Instruction string
	Rules       string
	Tools       []string
}

// Input is everything Build folds into the system prompt.
type Input struct {
	Role   Role
	Tools  []tools.Tool
	Skills []skills.Skill
	Cwd    string
}

// LoadRole resolves and parses one role.
func LoadRole(name string) (Role, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return Role{}, fmt.Errorf("invalid role name %q", name)
	}
	data, err := files.ReadFile("roles/" + name + ".toml")
	if err != nil {
		return Role{}, fmt.Errorf("role %q not found", name)
	}
	role, err := parseRole(data)
	if err != nil {
		return Role{}, fmt.Errorf("parse role %q: %w", name, err)
	}
	if strings.TrimSpace(role.Name) == "" {
		role.Name = name
	}
	return role, nil
}

func parseRole(data []byte) (Role, error) {
	fields, err := parseTOML(string(data))
	if err != nil {
		return Role{}, err
	}
	var role Role
	for key, value := range fields {
		switch key {
		case "name":
			role.Name, err = value.string()
		case "description":
			role.Description, err = value.string()
		case "instruction":
			role.Instruction, err = value.string()
		case "rules":
			role.Rules, err = value.string()
		case "tools":
			role.Tools, err = value.strings()
		default:
			err = fmt.Errorf("unknown field %q", key)
		}
		if err != nil {
			return Role{}, err
		}
	}
	return role, nil
}
