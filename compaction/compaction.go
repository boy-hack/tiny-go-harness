package compaction

import (
	"context"
	"fmt"
	"strings"

	"github.com/boy-hack/tiny-go-harness/llm"
)

const ReserveTokens = 16384

// Kind selects the compaction algorithm used by a harness.
type Kind string

const (
	// Window keeps a recent token span verbatim and incrementally summarizes the older span.
	Window Kind = "window"
	// Elision first reduces old tool output to its head and tail, then summarizes old turns.
	Elision Kind = "elision"
	// Boundary clears stale tool results, then summarizes everything before a recent boundary.
	Boundary Kind = "boundary"
)

// Summarize asks the model for one compaction summary.
type Summarize func(ctx context.Context, system, user string, maxTokens int) (text, stop string, err error)

// Request is one compaction attempt. Overflow forces recovery after the provider
// rejected the prompt for size.
type Request struct {
	History          []llm.Turn
	Window           int
	Summarize        Summarize
	Overflow         bool
	LastPromptTokens int
	OnStart          func(tokens int)
}

// EffectiveTokens returns the larger of the heuristic token estimate and the
// last provider-reported prompt token count when available.
func (r Request) EffectiveTokens(turns []llm.Turn) int {
	estimated := Tokens(turns)
	if r.LastPromptTokens > estimated {
		return r.LastPromptTokens
	}
	return estimated
}

// Result is the history the next model request should see.
type Result struct {
	History []llm.Turn
	Summary string
	Changed bool
}

// Algorithm compacts a transcript before it is sent to the model.
type Algorithm interface {
	Name() string
	Apply(context.Context, Request) (Result, error)
}

type Factory func() Algorithm

var factories = map[Kind]Factory{}

// Register adds an algorithm. Each algorithm package registers itself from init.
func Register(kind Kind, factory Factory) {
	if kind == "" || factory == nil {
		panic("compaction: invalid registration")
	}
	if _, ok := factories[kind]; ok {
		panic("compaction: duplicate algorithm " + string(kind))
	}
	factories[kind] = factory
}

// Open returns a new instance of the selected algorithm. An empty kind selects Window.
func Open(kind Kind) (Algorithm, error) {
	kind = Kind(strings.TrimSpace(string(kind)))
	if kind == "" {
		kind = Window
	}
	factory := factories[kind]
	if factory == nil {
		return nil, fmt.Errorf("unknown compaction algorithm %q", kind)
	}
	return factory(), nil
}

// Overflow reports a provider context-window failure.
func Overflow(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "too long") || strings.Contains(text, "context length") ||
		strings.Contains(text, "context_length") || strings.Contains(text, "context window") ||
		strings.Contains(text, "maximum context") || strings.Contains(text, "status 413")
}
