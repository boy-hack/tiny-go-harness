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

const contextConcludeAt = 0.85

// RoleTurns sets per-phase model-turn limits.
type RoleTurns struct {
	Bootstrap int
	Execute   int
	Decide    int
	Conclude  int
}

func defaultRoleTurns() RoleTurns {
	return RoleTurns{Bootstrap: 40, Execute: 80, Decide: 12, Conclude: 10}
}

// Config configures a DAG run.
type Config struct {
	// Provider is the model backend, shared by all phases.
	Provider llm.Provider
	// Tools is the base workspace tool registry. A nil registry starts empty.
	// The agent tool is always disabled in DAG mode.
	Tools tools.Registry
	// WorkDir is the working directory for local tools and graph.yaml.
	WorkDir string
	// Goal is the task description, carried by the begin node.
	Goal string
	// ExpectedResult describes the acceptance criteria, carried by the end node.
	ExpectedResult string

	// MaxPlannerRounds caps scheduler rounds. Zero uses 200.
	MaxPlannerRounds int
	// MaxSubGoals caps intent nodes. Zero uses 40.
	MaxSubGoals int
	// MaxEmptyRounds stops the run after this many consecutive Decide phases
	// produce no new pending intent. Zero uses 3.
	MaxEmptyRounds int
	// TaskTimeout is a wall-clock limit. Zero disables it.
	TaskTimeout time.Duration
	// Resume loads graph.yaml from WorkDir when the file exists.
	Resume bool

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
	// RoleTexts replaces individual role prompts. Empty fields keep the built-in text.
	RoleTexts RoleTexts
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
// Execute, and Decide through harness.Agent instances.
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
	beat     string
	round    int
	current  *Node
	final    string
	goal     string
	expected string
	htmlPath string
	window   int

	usageMu sync.Mutex
	usage   llm.Usage
}

// NewRunner builds a DAG runner. The graph is seeded when Run starts, unless
// Resume loads an existing graph.yaml.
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
	if cfg.ContextWindow <= 0 {
		_, cfg.ContextWindow = cfg.Provider.ModelLimits()
	}
	cfg.RoleTurns = normalizeRoleTurns(cfg.RoleTurns)

	store := NewStore()
	if strings.TrimSpace(cfg.WorkDir) != "" {
		store.SetWorkDir(cfg.WorkDir)
	}
	graphTools, toolCtx := NewGraphTools(store)
	toolCtx.setMaxIntents(cfg.MaxSubGoals)
	r := &Runner{
		cfg:        cfg,
		store:      store,
		toolCtx:    toolCtx,
		graphTools: graphTools,
		goal:       strings.TrimSpace(cfg.Goal),
		expected:   strings.TrimSpace(cfg.ExpectedResult),
		window:     cfg.ContextWindow,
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
	if rt.Conclude > 0 {
		d.Conclude = rt.Conclude
	}
	return d
}

// AddHandler registers an event handler. Handlers must be added before Run.
func (r *Runner) AddHandler(h Handler) {
	if h == nil {
		return
	}
	r.handlerMu.Lock()
	r.handlers = append(r.handlers, h)
	r.handlerMu.Unlock()
}

// Store exposes the underlying graph store.
func (r *Runner) Store() *Store { return r.store }

// Stats returns accumulated model token usage across all phases.
func (r *Runner) Stats() llm.Usage {
	r.usageMu.Lock()
	defer r.usageMu.Unlock()
	return r.usage
}

// Run seeds or resumes the graph and executes the scheduler until the goal is
// proved, a safety valve trips, or ctx is cancelled.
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
	loaded := false
	if r.cfg.Resume && strings.TrimSpace(r.cfg.WorkDir) != "" {
		if err := r.store.LoadYAML(r.cfg.WorkDir); err == nil {
			loaded = true
		}
	}
	var boot *Node
	if loaded {
		if begin := r.store.GetBeginNode(); begin != nil && strings.TrimSpace(begin.Detail) != "" {
			r.goal = begin.Detail
		}
		if end := r.store.GetEndNode(); end != nil {
			r.expected = end.Detail
		}
		if nodes := r.store.GetByKind(KindBootstrap); len(nodes) > 0 {
			boot = nodes[0]
		}
	} else {
		begin := SeedBegin(r.store, r.goal)
		end := SeedEnd(r.store, r.expected)
		boot = SeedBootstrap(r.store, begin.LocalID)
		r.emit(Seeded{BeginID: begin.LocalID, EndID: end.LocalID, BootstrapID: boot.LocalID, Run: r.state()})
	}
	if loaded {
		beginID, endID, bootID := "", "", ""
		if n := r.store.GetBeginNode(); n != nil {
			beginID = n.LocalID
		}
		if n := r.store.GetEndNode(); n != nil {
			endID = n.LocalID
		}
		if boot != nil {
			bootID = boot.LocalID
		}
		r.emit(Seeded{BeginID: beginID, EndID: endID, BootstrapID: bootID, Run: r.state()})
	}

	if boot != nil && boot.State == StateOpen && boot.ExecState != ExecFailed && boot.ExecState != ExecDone {
		if err := r.runWorker(ctx, PhaseBootstrap, RoleBootstrap, boot); err != nil && ctx.Err() == nil && !r.store.EndDone() {
			// A failed bootstrap still leaves the graph for Decide.
		}
		if ctx.Err() != nil {
			r.finish(false, "canceled", ctx.Err())
			return
		}
		if r.store.EndDone() {
			r.finish(true, "done", nil)
			return
		}
	}

	emptyStreak := 0
	for round := 1; round <= r.cfg.MaxPlannerRounds; round++ {
		if ctx.Err() != nil {
			r.finish(false, "canceled", ctx.Err())
			return
		}
		if r.timedOut() {
			r.finish(false, "timeout", errors.New("dag: task timeout"))
			return
		}
		r.round = round
		if r.store.EndDone() {
			r.finish(true, "done", nil)
			return
		}
		ready := r.store.ListReadyIntents()
		if len(ready) > 0 {
			intent := r.store.GetNode(ready[0].LocalID)
			emptyStreak = 0
			if err := r.runWorker(ctx, PhaseExecute, RoleExecute, intent); err != nil && ctx.Err() != nil {
				r.finish(false, "canceled", ctx.Err())
				return
			}
			if r.store.EndDone() {
				r.finish(true, "done", nil)
				return
			}
			continue
		}

		before := readyIDs(ready)
		if err := r.runDecide(ctx); err != nil && ctx.Err() != nil {
			r.finish(false, "canceled", ctx.Err())
			return
		}
		if r.store.EndDone() {
			r.finish(true, "done", nil)
			return
		}
		if !hasNewReady(before, r.store.ListReadyIntents()) {
			emptyStreak++
			if emptyStreak >= r.cfg.MaxEmptyRounds {
				r.finish(false, "exhausted", errors.New("dag: no claimable work after repeated planning"))
				return
			}
		} else {
			emptyStreak = 0
		}
	}
	r.finish(false, "exhausted", fmt.Errorf("dag: exceeded %d planner rounds", r.cfg.MaxPlannerRounds))
}

func (r *Runner) timedOut() bool {
	return r.cfg.TaskTimeout > 0 && time.Since(r.start) >= r.cfg.TaskTimeout
}

func (r *Runner) runDecide(ctx context.Context) error {
	r.phase = string(PhaseDecide)
	r.beat = string(SessionDecide)
	r.current = nil
	r.toolCtx.setSession(RoleDecide, SessionDecide, "")
	r.emit(PhaseStarted{Phase: r.phase, Run: r.state()})
	texts := r.roleTexts()
	question := "No intent is pending. Paused intents are not retried on their own. Resume one only when new evidence exists, or add 1 to 3 intents that differ in mechanism."
	_, _, err := r.runBeat(ctx, r.systemPrompt(texts.Decide), r.decideUser(question), r.cfg.RoleTurns.Decide, false, false)
	if err != nil && ctx.Err() == nil {
		r.toolCtx.setSession(RoleDecide, SessionDecide, "")
		_, _, err = r.runBeat(ctx, r.systemPrompt(texts.Decide), texts.DecideConverge, r.cfg.RoleTurns.Decide, false, true)
	}
	r.final = ""
	r.emit(PhaseEnded{Phase: r.phase, Final: "", Run: r.state()})
	return err
}

func (r *Runner) runWorker(ctx context.Context, phase Phase, role string, node *Node) error {
	if node == nil {
		return errors.New("dag: missing worker node")
	}
	if err := r.store.MarkRunning(node.LocalID); err != nil {
		return err
	}
	r.toolCtx.resetReview()
	r.phase = string(phase)
	r.current = node
	r.emit(PhaseStarted{Phase: r.phase, Node: node, Run: r.state()})

	texts := r.roleTexts()
	system := texts.Bootstrap
	conclude := texts.BootstrapConclude
	turns := r.cfg.RoleTurns.Bootstrap
	if role == RoleExecute {
		system = texts.Execute
		conclude = texts.ExecuteConclude
		turns = r.cfg.RoleTurns.Execute
	}
	system = r.systemPrompt(system)

	beat := SessionExploring
	user := r.exploreUser(node)
	var agentErr error
	resumes := 0
	forced := false
	cutoff := false
	for {
		if ctx.Err() != nil {
			agentErr = ctx.Err()
			break
		}
		r.beat = string(beat)
		r.toolCtx.setSession(role, beat, node.LocalID)
		watch := beat == SessionExploring
		_, high, err := r.runBeat(ctx, system, user, r.turnsFor(beat, turns), watch, false)
		if ctx.Err() != nil {
			agentErr = ctx.Err()
			break
		}
		if errors.Is(err, context.Canceled) && high {
			err = nil
		}
		agentErr = err
		if r.store.EndDone() {
			break
		}
		switch beat {
		case SessionExploring:
			if high {
				cutoff = true
			}
			beat = SessionConcluding
			user = conclude
			if err != nil {
				r.beat = string(beat)
				r.toolCtx.setSession(role, beat, node.LocalID)
				user = "The previous beat stopped with an error: " + err.Error() + "\nSave only the observations already in this session.\n\n" + conclude
				_, _, agentErr = r.runBeat(ctx, system, user, r.cfg.RoleTurns.Conclude, false, false)
				goto finishBeats
			}
			continue
		case SessionConcluding:
			if reason, ok := r.toolCtx.peekReview(); ok && !r.store.EndDone() {
				beat = SessionReviewing
				user = texts.Review + "\n\n" + r.store.RenderReviewMarkdown(node.LocalID, reason)
				continue
			}
			fresh := r.store.GetNode(node.LocalID)
			if cutoff && resumes < 8 && fresh != nil && fresh.State == StateOpen && fresh.ExecState == ExecRunning {
				resumes++
				cutoff = false
				beat = SessionExploring
				user = texts.ContinueExplore + r.store.RenderFocusMarkdown(node.LocalID)
				continue
			}
			if !forced && role == RoleExecute && fresh != nil && fresh.State == StateOpen && fresh.ExecState == ExecRunning {
				forced = true
				user = forceCompletePrompt
				continue
			}
			goto finishBeats
		default:
			goto finishBeats
		}
	}
finishBeats:
	fresh := r.store.GetNode(node.LocalID)
	if role == RoleBootstrap && agentErr == nil && ctx.Err() == nil && fresh != nil && fresh.State == StateOpen {
		_ = r.store.CompleteBootstrap(node.LocalID)
	} else if fresh != nil && fresh.ExecState == ExecRunning {
		r.store.FinishExecution(node.LocalID, agentErr)
	}
	r.current = nil
	r.beat = ""
	r.emit(PhaseEnded{Phase: r.phase, Node: node, Final: r.final, Run: r.state()})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func (r *Runner) turnsFor(beat SessionPhase, exploreTurns int) int {
	if beat == SessionExploring {
		return exploreTurns
	}
	return r.cfg.RoleTurns.Conclude
}

func (r *Runner) runBeat(ctx context.Context, system, user string, maxTurns int, watchWatermark, lockdown bool) (string, bool, error) {
	registry := tools.NewRegistry()
	for _, def := range r.cfg.Tools.GetAvailableTools() {
		if !workspaceAllowed(def.Name, r.beat, lockdown) {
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
		SystemPrompt:       system,
		TracePath:          r.cfg.TracePath,
		MaxTurns:           maxTurns,
		Thinking:           r.cfg.Thinking,
		ReasoningEffort:    r.cfg.ReasoningEffort,
		ContextWindow:      r.window,
		MaxConcurrentTools: r.cfg.MaxConcurrentTools,
		DisableAgentTool:   true,
	}, user)
	if err != nil {
		return "", false, err
	}
	defer agent.Close()

	beatCtx := ctx
	var cancel context.CancelFunc
	if watchWatermark {
		beatCtx, cancel = context.WithCancel(ctx)
		defer cancel()
	}
	var final string
	var high bool
	var agentErr error
	for ev := range agent.Run(beatCtx) {
		r.emit(AgentEvent{Phase: r.phase, Event: ev})
		switch e := ev.(type) {
		case harness.MessageEnd:
			if watchWatermark && overWatermark(e.Message.Usage, r.window) {
				high = true
				if cancel != nil {
					cancel()
				}
			}
		case harness.FinalResponse:
			final = e.Text
		case harness.AgentEnd:
			r.usageMu.Lock()
			r.usage.Input += e.Cost.Input
			r.usage.Output += e.Cost.Output
			r.usage.CacheRead += e.Cost.CacheRead
			r.usage.CacheWrite += e.Cost.CacheWrite
			r.usage.Reasoning += e.Cost.Reasoning
			r.usageMu.Unlock()
			agentErr = e.Error
		}
	}
	r.final = final
	return final, high, agentErr
}

func overWatermark(usage llm.Usage, window int) bool {
	if window <= 0 {
		return false
	}
	prompt := usage.Input + usage.CacheRead + usage.CacheWrite
	return prompt > 0 && float64(prompt) >= contextConcludeAt*float64(window)
}

func workspaceAllowed(name, beat string, lockdown bool) bool {
	switch name {
	case "bash", "write_file", "edit_file", "agent":
		if beat == string(SessionConcluding) || beat == string(SessionReviewing) || beat == string(SessionDecide) {
			return false
		}
	case "read_file", "grep", "glob", "ls":
		if lockdown {
			return false
		}
	}
	return true
}

func (r *Runner) systemPrompt(role string) string {
	if extra := strings.TrimSpace(r.cfg.ExtraInstructions); extra != "" {
		role += "\n\n" + extra
	}
	return role
}

func (r *Runner) roleTexts() RoleTexts {
	texts := DefaultRoleTexts()
	over := r.cfg.RoleTexts
	texts.Bootstrap = pickText(over.Bootstrap, texts.Bootstrap)
	texts.BootstrapConclude = pickText(over.BootstrapConclude, texts.BootstrapConclude)
	texts.Execute = pickText(over.Execute, texts.Execute)
	texts.ExecuteConclude = pickText(over.ExecuteConclude, texts.ExecuteConclude)
	texts.Decide = pickText(over.Decide, texts.Decide)
	texts.Review = pickText(over.Review, texts.Review)
	texts.DecideConverge = pickText(over.DecideConverge, texts.DecideConverge)
	texts.ContinueExplore = pickText(over.ContinueExplore, texts.ContinueExplore)
	return texts
}

func pickText(override, fallback string) string {
	if strings.TrimSpace(override) != "" {
		return override
	}
	return fallback
}

func (r *Runner) exploreUser(node *Node) string {
	return fmt.Sprintf("Goal: %s\n\nStart immediately. Current node id: %s\n\n%s", r.goal, node.LocalID, r.store.RenderFocusMarkdown(node.LocalID))
}

func (r *Runner) decideUser(question string) string {
	return question + "\n\n" + r.store.RenderBoardMarkdown()
}

func (r *Runner) onGraphChanged() {
	if r.out == nil {
		return
	}
	r.emit(GraphUpdated{Run: r.state()})
}

func (r *Runner) state() RunState {
	return RunState{
		Goal:      r.goal,
		Expected:  r.expected,
		Phase:     r.phase,
		Beat:      r.beat,
		Round:     r.round,
		CurrentID: nodeID(r.current),
		EndDone:   r.store.EndDone(),
		Summary:   r.store.DumpSummary(),
		StartedAt: r.start,
		UpdatedAt: time.Now(),
	}
}

func (r *Runner) finish(success bool, status string, err error) {
	r.emit(RunEnd{
		Success:    success,
		Status:     status,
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
	r.handlerMu.RLock()
	handlers := append([]Handler(nil), r.handlers...)
	r.handlerMu.RUnlock()
	for _, h := range handlers {
		h.HandleEvent(ev)
	}
	if r.out != nil {
		select {
		case r.out <- ev:
		case <-r.runCtx.Done():
		}
	}
}

func nodeID(n *Node) string {
	if n == nil {
		return ""
	}
	return n.LocalID
}

func readyIDs(nodes []*Node) map[string]bool {
	out := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n != nil {
			out[n.LocalID] = true
		}
	}
	return out
}

func hasNewReady(before map[string]bool, after []*Node) bool {
	for _, n := range after {
		if n != nil && !before[n.LocalID] {
			return true
		}
	}
	return false
}
