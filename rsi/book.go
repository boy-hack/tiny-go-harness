package rsi

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/boy-hack/tiny-go-harness/harness/dag"
)

// MaxPatchRunes is the maximum length of one prompt patch.
const MaxPatchRunes = 240

// ErrNoUpdate means the proposer or the book declined to change a span.
var ErrNoUpdate = errors.New("rsi: no update")

// Span is one editable piece of a role prompt.
type Span struct {
	ID   string `yaml:"id"`
	Text string `yaml:"text"`
}

// Book is the set of role prompts the optimizer can change.
type Book struct {
	Spans []Span `yaml:"spans"`
}

// Patch is one edit to one span.
type Patch struct {
	SpanID string
	Op     string // add, delete, or replace
	Text   string
}

// DefaultBook returns the built-in DAG role prompts as spans.
func DefaultBook() Book {
	texts := dag.DefaultRoleTexts()
	return Book{Spans: []Span{
		{ID: "bootstrap.job", Text: texts.Bootstrap},
		{ID: "bootstrap.conclude", Text: texts.BootstrapConclude},
		{ID: "execute.job", Text: texts.Execute},
		{ID: "execute.conclude", Text: texts.ExecuteConclude},
		{ID: "decide.job", Text: texts.Decide},
		{ID: "review", Text: texts.Review},
		{ID: "decide.converge", Text: texts.DecideConverge},
		{ID: "continue.explore", Text: texts.ContinueExplore},
	}}
}

// Render converts the book into the role texts a DAG runner loads.
func (b Book) Render() dag.RoleTexts {
	text := make(map[string]string, len(b.Spans))
	for _, span := range b.Spans {
		text[span.ID] = span.Text
	}
	return dag.RoleTexts{
		Bootstrap:         text["bootstrap.job"],
		BootstrapConclude: text["bootstrap.conclude"],
		Execute:           text["execute.job"],
		ExecuteConclude:   text["execute.conclude"],
		Decide:            text["decide.job"],
		Review:            text["review"],
		DecideConverge:    text["decide.converge"],
		ContinueExplore:   text["continue.explore"],
	}
}

// Apply returns a copy of the book with exactly one patch applied.
// add appends a paragraph. delete removes the first exact occurrence.
// replace overwrites the span body. The patch text must fit in MaxPatchRunes.
func (b Book) Apply(patches ...Patch) (Book, error) {
	if len(patches) != 1 {
		return Book{}, fmt.Errorf("rsi: expected one patch, got %d", len(patches))
	}
	patch := patches[0]
	if strings.TrimSpace(patch.Text) == "" {
		return Book{}, fmt.Errorf("rsi: empty patch")
	}
	if utf8.RuneCountInString(patch.Text) > MaxPatchRunes {
		return Book{}, fmt.Errorf("rsi: patch exceeds %d runes", MaxPatchRunes)
	}
	next := Book{Spans: make([]Span, len(b.Spans))}
	copy(next.Spans, b.Spans)
	index := -1
	for i, span := range next.Spans {
		if span.ID == patch.SpanID {
			index = i
			break
		}
	}
	if index < 0 {
		return Book{}, fmt.Errorf("rsi: unknown span %s", patch.SpanID)
	}
	switch patch.Op {
	case "add":
		if strings.Contains(next.Spans[index].Text, patch.Text) {
			return Book{}, ErrNoUpdate
		}
		body := strings.TrimRight(next.Spans[index].Text, "\n")
		next.Spans[index].Text = body + "\n\n" + patch.Text + "\n"
	case "delete":
		if !strings.Contains(next.Spans[index].Text, patch.Text) {
			return Book{}, fmt.Errorf("rsi: text not in span %s", patch.SpanID)
		}
		next.Spans[index].Text = strings.Replace(next.Spans[index].Text, patch.Text, "", 1)
	case "replace":
		next.Spans[index].Text = patch.Text
	default:
		return Book{}, fmt.Errorf("rsi: unknown patch op %s", patch.Op)
	}
	return next, nil
}

// Write stores the book as YAML.
func (b Book) Write(path string) error {
	raw, err := yaml.Marshal(b)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

// LoadBook reads a book written by Write.
func LoadBook(path string) (Book, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Book{}, err
	}
	var book Book
	if err := yaml.Unmarshal(raw, &book); err != nil {
		return Book{}, err
	}
	return book, nil
}
