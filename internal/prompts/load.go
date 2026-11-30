package prompts

import (
	"embed"
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/boy-hack/tiny-go-harness/harness/skills"
	"github.com/boy-hack/tiny-go-harness/tools"
)

//go:embed roles/*.toml
var files embed.FS

// Role is one roles/<name>.toml file. The file name, not this Name field, is
// the identity used to load it.
type Role struct {
	Name        string   `toml:"name"`
	Description string   `toml:"description"`
	Instruction string   `toml:"instruction"`
	Rules       string   `toml:"rules"`
	Tools       []string `toml:"tools"`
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
	var role Role
	meta, err := toml.Decode(string(data), &role)
	if err != nil {
		return Role{}, err
	}
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		return Role{}, fmt.Errorf("unknown field %q", undecoded[0].String())
	}
	return role, nil
}
