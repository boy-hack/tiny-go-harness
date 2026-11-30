package dag

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

// Phase identifies a scheduler stage.
type Phase string

const (
	PhaseBootstrap Phase = "bootstrap"
	PhaseExecute   Phase = "execute"
	PhaseDecide    Phase = "decide"
)

// RoleTurns sets per-phase model-turn limits.
type RoleTurns struct {
	Bootstrap int
	Execute   int
	Decide    int
}

func defaultRoleTurns() RoleTurns {
	return RoleTurns{Bootstrap: 40, Execute: 80, Decide: 12}
}

// Config configures a DAG run.
type Config struct {
	// Provider is the model backend, shared by all phases.
	Provider llm.Provider
	// Tools is the base workspace tool registry (read/write/bash/etc). A nil
	// registry starts empty. The agent tool is always disabled in DAG mode.
	Tools tools.Registry
	// WorkDir is the working directory for local tools.
	WorkDir string
	// Goal is the task description, carried by the begin node.
	Goal string
	// ExpectedResult describes the acceptance criteria, carried by the end node.
	ExpectedResult string

	// MaxPlannerRounds caps scheduler rounds. Zero uses 200.
	MaxPlannerRounds int
	// MaxSubGoals caps executable nodes before planning is skipped. Zero uses 40.
	MaxSubGoals int
	// MaxEmptyRounds stops the run after this many consecutive Decide phases
	// produce no claimable work. Zero uses 3.
	MaxEmptyRounds int

	// RoleTurns sets per-phase turn limits. Zero fields use the defaults.
	RoleTurns RoleTurns
	// Thinking and ReasoningEffort mirror harness.Config.
	Thinking        bool
	ReasoningEffort llm.Effort
	// ContextWindow overrides the provider context window when positive.
	ContextWindow int
	// MaxConcurrentTools limits simultaneous tool calls within one phase turn.
	MaxConcurrentTools int
	// ExtraInstructions appends application-specific rules to every role.
	ExtraInstructions string
	// Judge deterministically verifies a prove_end claim before the end node is
	// accepted. A nil judge trusts the model.
	Judge Judge
	// TracePath writes a JSONL event trace for every phase when non-empty.
	TracePath string

	// GenerateHTML enables the live DAG snapshot renderer.
	GenerateHTML bool
	// HTMLPath is the output file. Defaults to "<WorkDir>/graph.html".
	HTMLPath string
}

// Runner is a DAG scheduler. It owns the graph store and drives Bootstrap,
// Execute, and Decide phases through harness.Agent instances.
type Runner struct {
	cfg        Config
	store      *Store
	toolCtx    *toolContext
	graphTools []tools.BaseTool

	handlerMu sync.RWMutex
	handlers  []Handler

	out      chan<- Event
	runCtx   context.Context
	start    time.Time
	phase    string
	round    int
	current  *Node
	final    string
	goal     string
	expected string
	htmlPath string

	usageMu sync.Mutex
	usage   llm.Usage
}

// NewRunner builds a DAG runner and seeds its graph.
func NewRunner(cfg Config) (*Runner, error) {
	if cfg.Provider == nil {
		return nil, errors.New("dag: provider is required")
	}
	if cfg.Tools == nil {
		cfg.Tools = tools.NewRegistry()
	}
	if cfg.MaxPlannerRounds == 0 {
		cfg.MaxPlannerRounds = 200
	}
	if cfg.MaxSubGoals == 0 {
		cfg.MaxSubGoals = MaxTotalIntentsDefault
	}
	if cfg.MaxEmptyRounds == 0 {
		cfg.MaxEmptyRounds = 3
	}
	cfg.RoleTurns = normalizeRoleTurns(cfg.RoleTurns)

	store := NewStore()
	graphTools, toolCtx := NewGraphTools(store)
	r := &Runner{
		cfg:        cfg,
		store:      store,
		toolCtx:    toolCtx,
		graphTools: graphTools,
		goal:       strings.TrimSpace(cfg.Goal),
		expected:   strings.TrimSpace(cfg.ExpectedResult),
	}
	if r.goal == "" {
		r.goal = "(unspecified goal)"
	}
	toolCtx.setVerify(cfg.Judge, r.goal, r.expected, cfg.WorkDir)

	if cfg.GenerateHTML {
		path := cfg.HTMLPath
		if strings.TrimSpace(path) == "" {
			path = filepath.Join(cfg.WorkDir, "graph.html")
		}
		r.htmlPath = path
		r.AddHandler(NewHTMLRenderer(store, path))
	}
	store.SetOnChange(r.onGraphChanged)
	return r, nil
}

func normalizeRoleTurns(rt RoleTurns) RoleTurns {
	d := defaultRoleTurns()
	if rt.Bootstrap > 0 {
		d.Bootstrap = rt.Bootstrap
	}
	if rt.Execute > 0 {
		d.Execute = rt.Execute
	}
	if rt.Decide > 0 {
		d.Decide = rt.Decide
	}
	return d
}

// AddHandler registers an event handler. Handlers must be added before Run is
// called. The HTML renderer is one example; custom handlers may write YAML,
// forward events, or emit webhooks.
func (r *Runner) AddHandler(h Handler) {
	if h == nil {
		return
	}
	r.handlerMu.Lock()
	r.handlers = append(r.handlers, h)
	r.handlerMu.Unlock()
}

// Store exposes the underlying graph store for inspection and custom handlers.
func (r *Runner) Store() *Store { return r.store }

// Stats returns accumulated model token usage across all phases.
func (r *Runner) Stats() llm.Usage {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	return r.usage
}

// Run seeds the graph and executes the scheduler loop until the goal is proved,
// a safety valve trips, or ctx is cancelled. Consume the channel until it
// closes.
func (r *Runner) Run(ctx context.Context) <-chan Event {
	out := make(chan Event, 64)
	r.out = out
	r.runCtx = ctx
	go func() {
		defer close(out)
		r.run(ctx)
	}()
	return out
}

func (r *Runner) run(ctx context.Context) {
	r.start = time.Now()
	begin := SeedBegin(r.store, r.goal)
	end := SeedEnd(r.store, r.expected)
	boot := SeedBootstrap(r.store, begin.LocalID)
	r.emit(Seeded{BeginID: begin.LocalID, EndID: end.LocalID, BootstrapID: boot.LocalID, Run: r.state()})

	emptyStreak := 0
	for round := 1; round <= r.cfg.MaxPlannerRounds; round++ {
		if ctx.Err() != nil {
			r.finish(false, ctx.Err())
			return
		}
		r.round = round
		if r.store.EndDone() {
			r.finish(true, nil)
			return
		}

		claimed := r.store.ClaimIntent()
		if claimed == nil {
			if err := r.runPhase(ctx, PhaseDecide, nil); err != nil {
				r.finish(false, err)
				return
			}
			if r.store.EndDone() {
				r.finish(true, nil)
				return
			}
			if r.store.HasLiveSubGoals() {
				emptyStreak = 0
			} else {
				emptyStreak++
				if emptyStreak >= r.cfg.MaxEmptyRounds {
					r.finish(false, errors.New("dag: no claimable work after repeated planning"))
					return
				}
			}
			continue
		}

		emptyStreak = 0
		r.current = claimed
		phase := PhaseExecute
		if claimed.Kind == KindBootstrap {
			phase = PhaseBootstrap
		}
		if err := r.runPhase(ctx, phase, claimed); err != nil {
			r.finish(false, err)
			return
		}
		if r.store.EndDone() {
			r.finish(true, nil)
			return
		}
		r.current = nil
		if !r.store.HasLiveSubGoals() {
			if err := r.runPhase(ctx, PhaseDecide, nil); err != nil {
				r.finish(false, err)
				return
			}
			if r.store.EndDone() {
				r.finish(true, nil)
				return
			}
		}
	}
	r.finish(false, fmt.Errorf("dag: exceeded %d planner rounds", r.cfg.MaxPlannerRounds))
}

func (r *Runner) runPhase(ctx context.Context, phase Phase, node *Node) error {
	r.phase = string(phase)
	switch phase {
	case PhaseBootstrap:
		r.toolCtx.setPolicy(true, false, true, nodeID(node))
	case PhaseExecute:
		r.toolCtx.setPolicy(false, false, true, nodeID(node))
	case PhaseDecide:
		r.toolCtx.setPolicy(true, true, true, "")
	}
	r.emit(PhaseStarted{Phase: r.phase, Node: node, Run: r.state()})

	registry := tools.NewRegistry()
	for _, def := range r.cfg.Tools.GetAvailableTools() {
		if phase == PhaseDecide && isDecideBlockedTool(def.Name) {
			continue
		}
		if base, ok := r.cfg.Tools.Get(def.Name); ok {
			registry.Register(base)
		}
	}
	for _, gt := range r.graphTools {
		registry.Register(gt)
	}

	agent, err := harness.New(harness.Config{
		Provider:           r.cfg.Provider,
		Tools:              registry,
		WorkDir:            r.cfg.WorkDir,
		SystemPrompt:       r.systemPrompt(phase, node),
		TracePath:          r.cfg.TracePath,
		MaxTurns:           r.roleTurns(phase),
		Thinking:           r.cfg.Thinking,
		ReasoningEffort:    r.cfg.ReasoningEffort,
		ContextWindow:      r.cfg.ContextWindow,
		MaxConcurrentTools: r.cfg.MaxConcurrentTools,
		DisableAgentTool:   true,
	}, r.userPrompt(phase, node))
	if err != nil {
		r.emit(PhaseEnded{Phase: r.phase, Node: node, Final: "", Run: r.state()})
		return err
	}
	defer agent.Close()

	var final string
	for ev := range agent.Run(ctx) {
		r.emit(AgentEvent{Phase: r.phase, Event: ev})
		if fr, ok := ev.(harness.FinalResponse); ok {
			final = fr.Text
		}
		if end, ok := ev.(harness.AgentEnd); ok {
			r.usageMu.Lock()
			r.usage.Input += end.Cost.Input
			r.usage.Output += end.Cost.Output
			r.usage.CacheRead += end.Cost.CacheRead
			r.usage.CacheWrite += end.Cost.CacheWrite
			r.usage.Reasoning += end.Cost.Reasoning
			r.usageMu.Unlock()
		}
	}
	// Fallback: a worker that never called complete_intent must not remain
	// running forever, or the scheduler would spin on an empty claim queue.
	// Mark it blocked rather than done: the node did not finish, so claiming
	// it as done would silently drop unfinished work.
	if node != nil && node.State == StateRunning {
		r.store.ConcludeIntent(node.LocalID, StateBlocked, "runner fallback: worker ended without complete_intent")
	}
	r.final = final
	r.emit(PhaseEnded{Phase: r.phase, Node: node, Final: final, Run: r.state()})
	return nil
}

func (r *Runner) roleTurns(phase Phase) int {
	switch phase {
	case PhaseBootstrap:
		return r.cfg.RoleTurns.Bootstrap
	case PhaseExecute:
		return r.cfg.RoleTurns.Execute
	case PhaseDecide:
		return r.cfg.RoleTurns.Decide
	}
	return r.cfg.RoleTurns.Execute
}

func isDecideBlockedTool(name string) bool {
	switch name {
	case "bash", "write_file", "edit_file", "agent":
		return true
	default:
		return false
	}
}

func (r *Runner) systemPrompt(phase Phase, node *Node) string {
	var role string
	switch phase {
	case PhaseBootstrap:
		role = bootstrapRolePrompt
	case PhaseExecute:
		role = executeRolePrompt
	case PhaseDecide:
		role = decideRolePrompt
	}
	if extra := strings.TrimSpace(r.cfg.ExtraInstructions); extra != "" {
		role += "\n\n" + extra
	}
	return role + "\n\n" + r.renderContext(phase, node)
}

func (r *Runner) userPrompt(phase Phase, node *Node) string {
	switch phase {
	case PhaseBootstrap:
		return fmt.Sprintf("Goal: %s\n\nStart immediately. Current node id: %s", r.goal, nodeID(node))
	case PhaseExecute:
		summary := ""
		if node != nil {
			summary = node.Summary
		}
		return fmt.Sprintf("Work only this Sub Goal: %s\nCurrent node id: %s", summary, nodeID(node))
	case PhaseDecide:
		return "Review the graph below and decide the next step. Only edit the graph; do not probe or mutate the workspace."
	}
	return ""
}

func (r *Runner) renderContext(phase Phase, node *Node) string {
	var b strings.Builder
	b.WriteString("## Goal\n")
	fmt.Fprintf(&b, "- %s\n", r.goal)
	if r.expected != "" {
		fmt.Fprintf(&b, "## Expected result\n%s\n", r.expected)
	}
	if node != nil {
		b.WriteString("## Current node\n")
		fmt.Fprintf(&b, "- id: %s\n- kind: %s\n- summary: %s\n", node.LocalID, node.Kind, node.Summary)
		if node.Detail != "" {
			fmt.Fprintf(&b, "- detail: %s\n", node.Detail)
		}
	}

	switch phase {
	case PhaseBootstrap, PhaseExecute:
		if node != nil {
			if facts := r.store.FactsRelatedToIntent(node.LocalID, 8); len(facts) > 0 {
				b.WriteString("## Related facts\n")
				for _, f := range facts {
					fmt.Fprintf(&b, "- %s (%s): %s\n", f.LocalID, extraStr(f.Extra, "category"), f.Summary)
				}
			}
		}
		if findings := r.store.GetFindings(); len(findings) > 0 {
			b.WriteString("## Findings\n")
			for _, f := range findings {
				fmt.Fprintf(&b, "- %s: %s\n", f.LocalID, f.Summary)
			}
		}
	case PhaseDecide:
		if open := r.store.GetOpenIntentsForPlanner(30); len(open) > 0 {
			b.WriteString("## Open / running Sub Goals\n")
			for _, n := range open {
				fmt.Fprintf(&b, "- %s (%s, p%d): %s\n", n.LocalID, n.State, n.Priority, n.Summary)
			}
		} else {
			b.WriteString("## Open / running Sub Goals\n(none)\n")
		}
		if findings := r.store.GetFindings(); len(findings) > 0 {
			b.WriteString("## Findings\n")
			for _, f := range findings {
				fmt.Fprintf(&b, "- %s: %s\n", f.LocalID, f.Summary)
			}
		}
		fmt.Fprintf(&b, "## Graph counts\n%s\n", r.store.DumpSummary())
	}
	return b.String()
}

func (r *Runner) onGraphChanged() {
	r.emit(GraphUpdated{Run: r.state()})
}

func (r *Runner) state() RunState {
	return RunState{
		Goal:      r.goal,
		Expected:  r.expected,
		Phase:     r.phase,
		Round:     r.round,
		CurrentID: nodeID(r.current),
		EndDone:   r.store.EndDone(),
		Summary:   r.store.DumpSummary(),
		StartedAt: r.start,
		UpdatedAt: time.Now(),
	}
}

func (r *Runner) finish(success bool, err error) {
	r.emit(RunEnd{
		Success:    success,
		Goal:       r.goal,
		Summary:    r.store.DumpSummary(),
		HTMLPath:   r.htmlPath,
		Error:      err,
		StartedAt:  r.start,
		FinishedAt: time.Now(),
		Run:        r.state(),
	})
}

func (r *Runner) emit(ev Event) {
	if r.out != nil {
		if r.runCtx != nil {
			select {
			case r.out <- ev:
			case <-r.runCtx.Done():
			}
		} else {
			r.out <- ev
		}
	}
	r.handlerMu.RLock()
	handlers := append([]Handler(nil), r.handlers...)
	r.handlerMu.RUnlock()
	for _, h := range handlers {
		h.HandleEvent(ev)
	}
}

func nodeID(n *Node) string {
	if n == nil {
		return ""
	}
	return n.LocalID
}
