package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Skill is one SKILL.md.
type Skill struct {
	Name        string
	Description string
	Path        string
	Dir         string
	Body        string
	Disable     bool
}

type source struct {
	path   string
	single bool
}

// SkillManage keeps skill directories and individually added skills.
// List and Read scan them again, so later file edits stay visible.
// A skill added later replaces an earlier skill with the same name.
type SkillManage struct {
	mu      sync.RWMutex
	sources []source
	skills  map[string]Skill
	aliases map[string]Skill
}

type skillMeta struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Disable     bool   `yaml:"disable-model-invocation"`
}

var skipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
}

// NewManager returns an empty manager. Add directories with AddDir and one skill with AddSkill.
func NewManager() *SkillManage {
	return &SkillManage{
		skills:  map[string]Skill{},
		aliases: map[string]Skill{},
	}
}

// AddDir adds a directory whose child directories are skills.
// Each child must contain SKILL.md. Invalid children are skipped.
func (m *SkillManage) AddDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	m.add(source{path: filepath.Clean(dir)})
	return nil
}

// AddSkill adds one skill directory or one SKILL.md file.
func (m *SkillManage) AddSkill(path string) error {
	file, err := skillFile(path)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if !utf8.Valid(raw) {
		return fmt.Errorf("%s is not valid UTF-8", file)
	}
	if _, ok := parseSkill(file, raw); !ok {
		return fmt.Errorf("%s is not a valid skill", file)
	}
	m.add(source{path: filepath.Clean(file), single: true})
	return nil
}

// List returns the loaded skills, sorted by name.
func (m *SkillManage) List() []Skill {
	m.refresh()
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Skill, 0, len(m.skills))
	for _, skill := range m.skills {
		out = append(out, skill)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *SkillManage) ListAvailable() []Skill {
	m.refresh()
	out := make([]Skill, 0)
	for _, skill := range m.List() {
		if skill.Disable {
			continue
		}
		out = append(out, skill)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Read returns the full SKILL.md text. name matches the frontmatter name first,
// then the skill directory name.
func (m *SkillManage) Read(name string) (string, bool) {
	m.refresh()
	m.mu.RLock()
	skill, ok := m.skills[name]
	if !ok {
		skill, ok = m.aliases[name]
	}
	m.mu.RUnlock()
	if !ok {
		return "", false
	}
	data, err := os.ReadFile(skill.Path)
	if err != nil {
		return "", false
	}
	return string(data), true
}

func (m *SkillManage) add(src source) {
	m.mu.Lock()
	for _, existing := range m.sources {
		if existing == src {
			m.mu.Unlock()
			m.refresh()
			return
		}
	}
	m.sources = append(m.sources, src)
	m.mu.Unlock()
	m.refresh()
}

func (m *SkillManage) refresh() {
	m.mu.RLock()
	sources := append([]source(nil), m.sources...)
	m.mu.RUnlock()

	found := map[string]Skill{}
	aliases := map[string]Skill{}
	for _, src := range sources {
		if src.single {
			loadFile(src.path, found, aliases)
			continue
		}
		loadDir(src.path, found, aliases)
	}
	m.mu.Lock()
	m.skills = found
	m.aliases = aliases
	m.mu.Unlock()
}

func loadDir(dir string, found, aliases map[string]Skill) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "" || strings.HasPrefix(name, ".") || skipDirs[name] {
			continue
		}
		child := filepath.Join(dir, name)
		info, err := os.Stat(child)
		if err != nil || !info.IsDir() {
			continue
		}
		loadFile(filepath.Join(child, "SKILL.md"), found, aliases)
	}
}

func loadFile(file string, found, aliases map[string]Skill) {
	raw, err := os.ReadFile(file)
	if err != nil || !utf8.Valid(raw) {
		return
	}
	skill, ok := parseSkill(file, raw)
	if !ok {
		return
	}
	found[skill.Name] = skill
	aliases[filepath.Base(skill.Dir)] = skill
}

func skillFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return filepath.Join(path, "SKILL.md"), nil
	}
	return path, nil
}

// parseSkill splits SKILL.md the way zlite does. The YAML block runs from the
// first line to the next fence. A missing fence, invalid YAML, or an empty
// name or description is not a skill. Description whitespace is folded.
func parseSkill(path string, data []byte) (Skill, bool) {
	content := strings.TrimPrefix(string(data), "\uFEFF")
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return Skill{}, false
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return Skill{}, false
	}
	var meta skillMeta
	if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &meta); err != nil {
		return Skill{}, false
	}
	meta.Name = strings.TrimSpace(meta.Name)
	meta.Description = strings.Join(strings.Fields(meta.Description), " ")
	if meta.Name == "" || meta.Description == "" {
		return Skill{}, false
	}
	return Skill{
		Name:        meta.Name,
		Description: meta.Description,
		Path:        path,
		Dir:         filepath.Dir(path),
		Body:        strings.TrimSpace(strings.Join(lines[end+1:], "\n")),
		Disable:     meta.Disable,
	}, true
}
