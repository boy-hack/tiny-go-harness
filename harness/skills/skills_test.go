package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillDirectory(t *testing.T) {
	root := t.TempDir()
	review := filepath.Join(root, "review", "SKILL.md")
	writeSkill(t, review, "---\nname: code-review\ndescription: Review a change\ndisable-model-invocation: true\n---\n\nReview carefully.\n")
	writeSkill(t, filepath.Join(root, "deploy", "SKILL.md"), "---\nname: deploy\ndescription: |\n  Ship the\n  change\n---\n\nDeploy it.\n")
	writeSkill(t, filepath.Join(root, "notes.md"), "---\nname: notes\ndescription: Loose file\n---\n")
	writeSkill(t, filepath.Join(root, "review", "child", "SKILL.md"), "---\nname: hidden-child\ndescription: Nested\n---\n")
	writeSkill(t, filepath.Join(root, "node_modules", "pkg", "SKILL.md"), "---\nname: dependency\ndescription: Skip\n---\n")
	writeSkill(t, filepath.Join(root, ".hidden", "SKILL.md"), "---\nname: hidden\ndescription: Skip\n---\n")

	manage := NewManager()
	if err := manage.AddDir(root); err != nil {
		t.Fatal(err)
	}
	got := map[string]Skill{}
	for _, skill := range manage.List() {
		got[skill.Name] = skill
	}
	if len(got) != 2 {
		t.Fatalf("skills = %+v", got)
	}
	if !got["code-review"].Disable || got["code-review"].Dir != filepath.Dir(review) || got["code-review"].Body != "Review carefully." {
		t.Fatalf("review = %+v", got["code-review"])
	}
	if got["deploy"].Description != "Ship the change" {
		t.Fatalf("deploy = %+v", got["deploy"])
	}
}

func TestSkillParseAndRead(t *testing.T) {
	root := t.TempDir()
	quoted := "---\r\nname: quoted\r\ndescription: 'it''s ready: now'\r\n---\r\n\r\nParagraph one.\r\n\r\nParagraph two.\r\n"
	writeSkill(t, filepath.Join(root, "quoted", "SKILL.md"), quoted)
	writeSkill(t, filepath.Join(root, "empty", "SKILL.md"), "---\nname: empty\n---\n\nNo description\n")
	writeSkill(t, filepath.Join(root, "broken", "SKILL.md"), "---\nname: broken\ndescription:\n  - not a string\n---\n\nSkip\n")
	writeSkill(t, filepath.Join(root, "open", "SKILL.md"), "---\nname: open\ndescription: missing close\n")
	writeSkill(t, filepath.Join(root, "noname", "SKILL.md"), "---\ndescription: Missing name\n---\n")
	writeSkill(t, filepath.Join(root, "a", "SKILL.md"), "---\nname: same\ndescription: First\n---\n\nA\n")
	writeSkill(t, filepath.Join(root, "b", "SKILL.md"), "---\nname: same\ndescription: Second\n---\n\nB\n")

	manage := NewManager()
	if err := manage.AddDir(root); err != nil {
		t.Fatal(err)
	}
	got := map[string]Skill{}
	for _, skill := range manage.List() {
		got[skill.Name] = skill
	}
	if got["quoted"].Description != "it's ready: now" || got["quoted"].Body != "Paragraph one.\n\nParagraph two." {
		t.Fatalf("quoted = %+v", got["quoted"])
	}
	if _, ok := got["empty"]; ok {
		t.Fatal("empty description was loaded")
	}
	if _, ok := got["broken"]; ok {
		t.Fatal("invalid description was loaded")
	}
	if _, ok := got["open"]; ok {
		t.Fatal("unclosed frontmatter was loaded")
	}
	if _, ok := got["noname"]; ok {
		t.Fatal("missing name was loaded")
	}
	if got["same"].Description != "Second" {
		t.Fatalf("duplicate = %+v", got["same"])
	}

	text, ok := manage.Read("quoted")
	if !ok || text != quoted {
		t.Fatalf("read name ok=%v text=%q", ok, text)
	}
	if text, ok = manage.Read("a"); !ok || !strings.Contains(text, "First") {
		t.Fatalf("read directory ok=%v text=%q", ok, text)
	}
	if _, ok = manage.Read("missing"); ok {
		t.Fatal("missing skill was found")
	}
	if err := NewManager().AddDir(filepath.Join(root, "missing-dir")); err == nil {
		t.Fatal("missing directory returned nil error")
	}
}

func TestAddSkillOverridesDirectory(t *testing.T) {
	root := t.TempDir()
	writeSkill(t, filepath.Join(root, "group", "kept", "SKILL.md"), "---\nname: kept\ndescription: From directory\n---\n\nDir\n")
	singleDir := filepath.Join(root, "one")
	writeSkill(t, filepath.Join(singleDir, "SKILL.md"), "---\nname: one-skill\ndescription: Single directory\n---\n\nOne\n")
	singleFile := filepath.Join(root, "file", "SKILL.md")
	writeSkill(t, singleFile, "---\nname: kept\ndescription: Single file\n---\n\nFile\n")

	manage := NewManager()
	if err := manage.AddDir(filepath.Join(root, "group")); err != nil {
		t.Fatal(err)
	}
	if err := manage.AddSkill(singleDir); err != nil {
		t.Fatal(err)
	}
	if err := manage.AddSkill(singleFile); err != nil {
		t.Fatal(err)
	}
	if err := manage.AddSkill(filepath.Join(root, "bad.md")); err == nil {
		t.Fatal("invalid skill returned nil error")
	}

	got := map[string]Skill{}
	for _, skill := range manage.List() {
		got[skill.Name] = skill
	}
	if len(got) != 2 || got["one-skill"].Body != "One" || got["kept"].Description != "Single file" {
		t.Fatalf("skills = %+v", got)
	}
}

func writeSkill(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
