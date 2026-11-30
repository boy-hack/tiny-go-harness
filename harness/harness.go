package harness

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/boy-hack/tiny-go-harness/harness/goal"
	"github.com/boy-hack/tiny-go-harness/harness/mcp"
	"github.com/boy-hack/tiny-go-harness/harness/skills"
	"github.com/boy-hack/tiny-go-harness/internal/prompts"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"

	"github.com/boy-hack/tiny-go-harness/compaction"
	_ "github.com/boy-hack/tiny-go-harness/compaction/boundary"
	_ "github.com/boy-hack/tiny-go-harness/compaction/elision"
	_ "github.com/boy-hack/tiny-go-harness/compaction/window"
)

const (
	maxTurns                  = 99
	defaultTimeout            = 600 * time.Second
	defaultMaxConcurrentTools = 10
)

// ErrMaxTurnsReached is returned (wrapped with turn details) when an agent
// exhausts its MaxTurns budget without completing.
var ErrMaxTurnsReached = errors.New("harness: max turns reached")

// Config defines an agent's model, environment, and execution limits.
type Config struct {
	Provider llm.Provider
	Tools    tools.Registry
	WorkDir  string
	Role     string
	// SystemPrompt replaces the role's description and instructions. Tool, skill,
	// and working-directory sections are still generated.
	SystemPrompt string
	// ExtraInstructions appends application-specific rules to the selected role.
	ExtraInstructions string
	Skills            *skills.SkillManage
	Servers           []*mcp.Client
	Thinking          bool
	ReasoningEffort   llm.Effort
	Compaction        compaction.Kind
	// ContextWindow overrides the provider's context window when positive.
	ContextWindow int
	MaxTurns      int
	// TurnTimeout limits a single model streaming call. Zero uses the 600s default.
	TurnTimeout time.Duration
	// MaxConcurrentTools limits simultaneous tool calls within one turn.
	// Zero uses the default of 10.
	MaxConcurrentTools int
	// MaxRepeatedToolCalls triggers a self-correction steering hint when the
	// exact same tool call (name + arguments) is repeated this many times.
	// Zero uses the default of 3; negative disables loop detection.
	MaxRepeatedToolCalls int
	// DisableAgentTool removes the built-in "agent" subagent tool. Set it when
	// the run must not delegate to nested agents (for example a DAG scheduler
	// that owns the graph as the source of truth).
	DisableAgentTool bool
	History          []llm.Turn
	// Goal enables goal-driven execution. The controller owns the objective
	// state machine; GoalTokenBudget seeds a new objective (0 = unlimited).
	Goal            *goal.Controller
	GoalTokenBudget int64
	// Hooks intercepts model calls and tool executions.
	Hooks Hooks
	// TracePath writes a JSONL event trace to disk when non-empty.
	TracePath string
	// TraceWriter writes a JSONL event trace to an io.Writer when non-nil
	// (takes precedence over TracePath).
	TraceWriter io.Writer
}

type Turn struct {
	History  []llm.Turn
	Message  llm.Message
	Provider llm.Provider
	Thinking bool
	Effort   llm.Effort
}

// Agent owns one mutable session. Use a separate Agent for each concurrent session.
type Agent struct {
	cfg        *Config
	compact    compaction.Algorithm
	trace      *traceSink
	mu         sync.Mutex
	usage      llm.Usage
	lastPrompt int
	steer      []llm.Turn
	follow     []llm.Turn
	history    []llm.Turn
	userPrompt string
	goalPrompt string
}

// New creates an agent. userPrompt, when non-empty, is the initial user turn.
func New(cfg Config, userPrompt string) (*Agent, error) {
	if cfg.Provider == nil {
		return nil, errors.New("harness provider is required")
	}
	if cfg.Tools == nil {
		cfg.Tools = tools.NewRegistry()
	}
	if cfg.ContextWindow <= 0 {
		_, cfg.ContextWindow = cfg.Provider.ModelLimits()
	}
	if cfg.ContextWindow <= 0 {
		return nil, errors.New("provider context window must be positive")
	}
	if cfg.MaxTurns == 0 {
		cfg.MaxTurns = maxTurns
	}
	if cfg.TurnTimeout <= 0 {
		cfg.TurnTimeout = defaultTimeout
	}
	if cfg.MaxConcurrentTools == 0 {
		cfg.MaxConcurrentTools = defaultMaxConcurrentTools
	}
	if cfg.MaxConcurrentTools < 0 {
		return nil, errors.New("harness max concurrent tools must be positive")
	}
	if cfg.MaxRepeatedToolCalls == 0 {
		cfg.MaxRepeatedToolCalls = defaultMaxRepeatedToolCalls
	}
	algo, err := compaction.Open(cfg.Compaction)
	if err != nil {
		return nil, err
	}
	trace, err := newTraceSink(cfg.TracePath, cfg.TraceWriter)
	if err != nil {
		return nil, err
	}
	roleName := strings.TrimSpace(cfg.Role)
	if roleName == "" {
		roleName = "coder"
	}
	role, err := prompts.LoadRole(roleName)
	if err != nil {
		return nil, err
	}
	if cfg.SystemPrompt != "" {
		role.Description = cfg.SystemPrompt
		role.Instruction = ""
		role.Rules = ""
	}
	if cfg.ExtraInstructions != "" {
		role.Instruction += "\n\n" + cfg.ExtraInstructions
	}
	agent := &Agent{cfg: &cfg, compact: algo, trace: trace, userPrompt: userPrompt, goalPrompt: userPrompt}

	if cfg.Skills != nil {
		cfg.Tools.Register(tools.NewReadSkillTool(cfg.Skills))
	}
	if !cfg.DisableAgentTool {
		cfg.Tools.Register(tools.NewAgentTool(agent.runAgentTool))
	}

	if err := attachMCP(context.Background(), cfg.Tools, cfg.Servers); err != nil {
		_ = trace.Close()
		return nil, err
	}

	if cfg.History != nil {
		agent.history = cfg.History
	} else {
		system, err := prompts.BuildSystemPrompt(prompts.Input{
			Role:   role,
			Tools:  cfg.Tools.GetAvailableTools(),
			Skills: listedSkills(cfg.Skills),
			Cwd:    cfg.WorkDir,
		})
		if err != nil {
			_ = closeMCP(cfg.Servers)
			_ = trace.Close()
			return nil, err
		}
		agent.history = []llm.Turn{textTurn(llm.RoleSystem, system)}
	}
	return agent, nil
}

// SetHistory replaces the session transcript without generating a system prompt.
func (a *Agent) SetHistory(turns []llm.Turn) {
	a.mu.Lock()
	a.history = append([]llm.Turn(nil), turns...)
	a.mu.Unlock()
}

// Close closes configured MCP clients.
func (a *Agent) Close() error {
	return errors.Join(closeMCP(a.cfg.Servers), a.trace.Close())
}

// History returns a copy of the current transcript.
func (a *Agent) History() []llm.Turn {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]llm.Turn(nil), a.history...)
}

// Steer queues an instruction to insert after the current tool calls.
func (a *Agent) Steer(text string) {
	a.queue(&a.steer, text)
}

// FollowUp queues a task to process after the current final response.
func (a *Agent) FollowUp(text string) {
	a.queue(&a.follow, text)
}

// PauseGoal marks the active objective paused. It takes effect at the next
// turn boundary and is only reachable through this explicit call.
func (a *Agent) PauseGoal(reason string) error {
	if a.cfg.Goal == nil {
		return errors.New("harness goal is not enabled")
	}
	return a.cfg.Goal.Pause(context.Background(), reason)
}

// ResumeGoal resumes a paused objective.
func (a *Agent) ResumeGoal() error {
	if a.cfg.Goal == nil {
		return errors.New("harness goal is not enabled")
	}
	return a.cfg.Goal.Resume(context.Background())
}

// Run executes the model/tool loop. Consume events until the channel closes.
func (a *Agent) Run(ctx context.Context) <-chan Event {
	a.mu.Lock()
	if strings.TrimSpace(a.userPrompt) != "" {
		a.history = append(a.history, textTurn(llm.RoleUser, a.userPrompt))
		a.userPrompt = ""
	}
	a.mu.Unlock()
	out := make(chan Event, 64)
	go func() {
		defer close(out)
		a.run(ctx, out)
	}()
	return out
}

func (a *Agent) run(ctx context.Context, out chan<- Event) {
	a.emit(ctx, out, AgentStart{})
	var err error
	recovered := false
	var final llm.Message
	loops := newLoopTracker(a.cfg.MaxRepeatedToolCalls)

	if a.cfg.Goal != nil {
		objective, prepareErr := a.cfg.Goal.Prepare(ctx, a.goalPrompt, a.cfg.GoalTokenBudget)
		if prepareErr != nil {
			a.emit(ctx, out, AgentEnd{Messages: a.History(), Cost: a.Stats(), Error: prepareErr})
			return
		}
		a.emit(ctx, out, GoalUpdate{Status: objective.Status, Snapshot: a.cfg.Goal.Snapshot()})
		switch objective.Status {
		case goal.StatusComplete:
			a.emit(ctx, out, GoalCompleted{Snapshot: a.cfg.Goal.Snapshot()})
			a.emit(ctx, out, FinalResponse{})
			a.emit(ctx, out, AgentEnd{Messages: a.History(), Cost: a.Stats()})
			return
		case goal.StatusBlocked:
			a.emit(ctx, out, GoalBlocked{Failure: objective.LastFailure, Snapshot: a.cfg.Goal.Snapshot()})
			a.emit(ctx, out, FinalResponse{})
			a.emit(ctx, out, AgentEnd{Messages: a.History(), Cost: a.Stats()})
			return
		case goal.StatusPaused:
			a.emit(ctx, out, GoalPaused{Reason: objective.PauseReason, Snapshot: a.cfg.Goal.Snapshot()})
			a.emit(ctx, out, FinalResponse{})
			a.emit(ctx, out, AgentEnd{Messages: a.History(), Cost: a.Stats()})
			return
		}
	}

loop:
	for turn := 1; turn <= a.cfg.MaxTurns; turn++ {
		if ctx.Err() != nil {
			err = ctx.Err()
			break loop
		}
		if a.cfg.Goal != nil {
			if a.cfg.Goal.OverBudget() {
				a.emit(ctx, out, GoalBudgetExhausted{Budget: a.cfg.Goal.Budget(), Used: a.cfg.Goal.TokensUsed(), Snapshot: a.cfg.Goal.Snapshot()})
				err = goal.ErrBudgetExhausted
				break loop
			}
			if a.cfg.Goal.Status() == goal.StatusPaused {
				a.emit(ctx, out, GoalPaused{Reason: a.cfg.Goal.PauseReason(), Snapshot: a.cfg.Goal.Snapshot()})
				break loop
			}
		}
		a.emit(ctx, out, TurnStart{Index: turn})
		a.prepare(ctx, out)
		msg, streamErr := a.stream(ctx, out, turn)
		if streamErr != nil {
			if !recovered && compaction.Overflow(streamErr) && a.compactHistory(ctx, out, true) {
				recovered = true
				continue
			}
			err = streamErr
			break
		}
		assistant := llm.Turn{Role: llm.RoleAssistant, Content: append([]llm.ContentBlock(nil), msg.Content...)}
		a.append(assistant)
		a.emit(ctx, out, MessageEnd{Message: msg})
		if msg.StopReason == llm.StopError || msg.StopReason == llm.StopAborted {
			err = errors.New(firstText(msg.Error, string(msg.StopReason)))
			a.emit(ctx, out, TurnEnd{Message: msg})
			break
		}
		calls := msg.ToolCalls()
		if len(calls) == 0 {
			final = msg
			a.emit(ctx, out, TurnEnd{Message: msg})
			if a.cfg.Goal != nil {
				var terminal bool
				terminal, err = a.finishGoal(ctx, out, turn, msg)
				if terminal {
					break
				}
				if turn == a.cfg.MaxTurns {
					err = fmt.Errorf("%w: goal not achieved within %d turns", ErrMaxTurnsReached, a.cfg.MaxTurns)
					break
				}
				continue
			}
			if !a.drain(true) && !a.drain(false) {
				break
			}
			continue
		}
		if turn == a.cfg.MaxTurns {
			err = fmt.Errorf("%w: reached %d turns", ErrMaxTurnsReached, a.cfg.MaxTurns)
			break
		}
		results := a.execute(ctx, out, calls, msg.StopReason == llm.StopLength)
		a.append(results...)
		for _, call := range calls {
			if count, triggered := loops.Observe(call); triggered {
				a.emit(ctx, out, LoopDetected{Tool: call.Name, Args: string(call.Arguments), Count: count})
				a.Steer(fmt.Sprintf("[loop detector]: You have called %s with identical arguments %d times. Stop repeating this call and try a different approach or conclude with your findings.", call.Name, count))
				break
			}
		}
		a.emit(ctx, out, TurnEnd{Message: msg, Results: results})
		a.drain(true)
	}
	a.emit(ctx, out, FinalResponse{Message: final, Text: final.Text()})
	a.emit(ctx, out, AgentEnd{Messages: a.History(), Cost: a.Stats(), Error: err})
}

func (a *Agent) prepare(ctx context.Context, out chan<- Event) {
	a.compactHistory(ctx, out, false)
}

func (a *Agent) stream(ctx context.Context, out chan<- Event, turn int) (llm.Message, error) {
	callCtx, cancel := context.WithTimeout(ctx, a.cfg.TurnTimeout)
	defer cancel()
	a.mu.Lock()
	req := llm.Request{
		Messages: a.requestMessages(),
		Tools:    a.cfg.Tools.GetAvailableTools(),
		Thinking: a.cfg.Thinking, ReasoningEffort: a.cfg.ReasoningEffort,
	}
	provider := a.cfg.Provider
	a.mu.Unlock()
	if a.cfg.Hooks.BeforeModelCall != nil {
		a.cfg.Hooks.BeforeModelCall(callCtx, turn, &req)
	}
	req.OnRetry = a.retryObserver(ctx, out)
	a.emit(ctx, out, MessageStart{Message: llm.Turn{Role: llm.RoleAssistant}})
	var msg llm.Message
	var saw bool
	for event, err := range provider.Stream(callCtx, req) {
		if err != nil && event.Type != llm.EventDone {
			return msg, err
		}
		if event.Type == llm.EventDone {
			msg = event.Message
			saw = true
			a.recordModel(msg)
			if err != nil {
				return msg, err
			}
			continue
		}
		a.emit(ctx, out, MessageUpdate{Delta: event})
	}
	if !saw {
		return llm.Message{}, errors.New("provider stream ended without a message")
	}
	return msg, nil
}

func (a *Agent) recordModel(msg llm.Message) {
	a.mu.Lock()
	a.usage.Input += msg.Usage.Input
	a.usage.Output += msg.Usage.Output
	a.usage.CacheRead += msg.Usage.CacheRead
	a.usage.CacheWrite += msg.Usage.CacheWrite
	a.usage.Reasoning += msg.Usage.Reasoning
	if prompt := msg.Usage.Input + msg.Usage.CacheRead + msg.Usage.CacheWrite; prompt > 0 {
		a.lastPrompt = prompt
	}
	a.mu.Unlock()
	if a.cfg.Goal != nil {
		if total := usageTotal(msg.Usage); total > 0 {
			_ = a.cfg.Goal.RecordTokens(context.Background(), total)
		}
	}
}

// requestMessages returns the transcript for one model call. When a goal is
// enabled, a fresh snapshot is appended at the tail so compaction cannot drop
// the objective and dynamic counters (such as tokens used) do not invalidate
// the prompt KV-cache prefix. Callers must hold a.mu.
func (a *Agent) requestMessages() []llm.Turn {
	messages := append([]llm.Turn(nil), a.history...)
	if a.cfg.Goal == nil {
		return messages
	}
	snapshot := a.cfg.Goal.Snapshot()
	if snapshot == "" {
		return messages
	}
	return append(messages, textTurn(llm.RoleUser, snapshot))
}

// finishGoal evaluates a candidate final answer against the goal. It returns
// true when the run should terminate, and an error for blocked or budget
// exhaustion.
func (a *Agent) finishGoal(ctx context.Context, out chan<- Event, turn int, msg llm.Message) (bool, error) {
	history := a.History()
	decision, err := a.cfg.Goal.EvaluateTurn(ctx, goal.Context{
		FinalText: msg.Text(),
		History:   history,
		WorkDir:   a.cfg.WorkDir,
		Turns:     turn,
		ToolsUsed: countToolUses(history),
	})
	if err != nil {
		return true, err
	}
	snapshot := a.cfg.Goal.Snapshot()
	switch decision.Action {
	case goal.ActionContinue:
		a.emit(ctx, out, GoalContinuation{
			Status:   goal.StatusActive,
			Feedback: decision.Feedback,
			Failure:  decision.FailureKey,
			Snapshot: snapshot,
		})
		if strings.TrimSpace(decision.Feedback) != "" {
			a.append(textTurn(llm.RoleUser, decision.Feedback))
		}
		return false, nil
	case goal.ActionComplete:
		a.emit(ctx, out, GoalCompleted{Evidence: decision.Evidence, Snapshot: snapshot})
		return true, nil
	case goal.ActionPause:
		a.emit(ctx, out, GoalPaused{Reason: a.cfg.Goal.PauseReason(), Snapshot: snapshot})
		return true, nil
	case goal.ActionBlocked:
		a.emit(ctx, out, GoalBlocked{Failure: decision.FailureKey, Snapshot: snapshot})
		return true, goal.ErrBlocked
	case goal.ActionBudgetExhausted:
		a.emit(ctx, out, GoalBudgetExhausted{Budget: a.cfg.Goal.Budget(), Used: a.cfg.Goal.TokensUsed(), Snapshot: snapshot})
		return true, goal.ErrBudgetExhausted
	default:
		return true, fmt.Errorf("goal: unknown decision action %q", decision.Action)
	}
}

// Stats returns accumulated model tokens, call count, and model time.
func (a *Agent) Stats() llm.Usage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.usage
}

func (a *Agent) execute(ctx context.Context, out chan<- Event, calls []tools.ToolCall, truncated bool) []llm.Turn {
	results := make([]llm.Turn, len(calls))
	if truncated {
		for i, call := range calls {
			results[i] = toolResult(call.ID, "tool arguments were truncated", true)
		}
		return results
	}
	var wg sync.WaitGroup
	workers := min(a.cfg.MaxConcurrentTools, len(calls))
	jobs := make(chan int)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				call := calls[index]
				started := time.Now()
				a.emit(ctx, out, ToolStart{ID: call.ID, Name: call.Name, Args: string(call.Arguments)})
				var result tools.ToolResult
				if a.cfg.Hooks.BeforeToolCall != nil {
					if hookErr := a.cfg.Hooks.BeforeToolCall(ctx, call); hookErr != nil {
						result = tools.ToolResult{ToolCallID: call.ID, Output: hookErr.Error(), IsError: true}
					}
				}
				if result.ToolCallID == "" && !result.IsError {
					result = a.cfg.Tools.Execute(ctx, call)
				}
				if result.IsError {
					result.Output = recoveryHint(call.Name, result.Output)
				}
				elapsed := time.Since(started)
				if a.cfg.Hooks.AfterToolCall != nil {
					a.cfg.Hooks.AfterToolCall(ctx, call, result, elapsed)
				}
				a.emit(ctx, out, ToolEnd{ID: call.ID, Name: call.Name, Output: result.Output, IsError: result.IsError, Duration: elapsed.Milliseconds()})
				results[index] = toolResult(call.ID, result.Output, result.IsError)
			}
		}()
	}
	for index := range calls {
		jobs <- index
	}
	close(jobs)
	wg.Wait()
	return results
}

func (a *Agent) compactHistory(ctx context.Context, out chan<- Event, overflow bool) bool {
	a.mu.Lock()
	history := append([]llm.Turn(nil), a.history...)
	window := a.cfg.ContextWindow
	lastPrompt := a.lastPrompt
	a.mu.Unlock()
	started := false
	result, err := a.compact.Apply(context.WithValue(ctx, retryEventsKey{}, out), compaction.Request{
		History: history, Window: window, Overflow: overflow, LastPromptTokens: lastPrompt, Summarize: a.summarize,
		OnStart: func(tokens int) {
			if !started {
				started = true
				a.emit(ctx, out, CompactStart{Tokens: tokens})
			}
		},
	})
	if err != nil || !result.Changed {
		return false
	}
	a.mu.Lock()
	a.history = result.History
	a.lastPrompt = 0
	a.mu.Unlock()
	if !started {
		a.emit(ctx, out, CompactStart{Tokens: compaction.Tokens(history)})
	}
	a.emit(ctx, out, CompactEnd{Summary: result.Summary, Kept: len(result.History)})
	return true
}

func (a *Agent) summarize(ctx context.Context, system, user string, maxTokens int) (string, string, error) {
	callCtx, cancel := context.WithTimeout(ctx, a.cfg.TurnTimeout)
	defer cancel()
	msg, err := a.cfg.Provider.Complete(callCtx, llm.Request{
		Messages:  []llm.Turn{textTurn(llm.RoleSystem, system), textTurn(llm.RoleUser, user)},
		MaxTokens: maxTokens,
		OnRetry:   a.retryObserver(ctx, retryEvents(ctx)),
	})
	if err != nil {
		return "", "", err
	}
	return msg.Text(), string(msg.StopReason), nil
}

type retryEventsKey struct{}

func retryEvents(ctx context.Context) chan<- Event {
	out, _ := ctx.Value(retryEventsKey{}).(chan<- Event)
	return out
}

func (a *Agent) retryObserver(ctx context.Context, out chan<- Event) func(llm.RetryInfo) {
	return func(info llm.RetryInfo) {
		if out != nil {
			a.emit(ctx, out, LLMRetry{
				Provider: info.Provider, Attempt: info.Attempt, Max: info.Max,
				Delay: info.Delay, Error: info.Error, Status: info.Status,
			})
		}
	}
}

func (a *Agent) emit(ctx context.Context, out chan<- Event, event Event) {
	a.trace.Record(event)
	send(ctx, out, event)
}

func (a *Agent) drain(steering bool) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	source := &a.follow
	if steering {
		source = &a.steer
	}
	if len(*source) == 0 {
		return false
	}
	a.history = append(a.history, *source...)
	*source = nil
	return true
}

func (a *Agent) append(turns ...llm.Turn) {
	a.mu.Lock()
	a.history = append(a.history, turns...)
	a.mu.Unlock()
}

func (a *Agent) queue(target *[]llm.Turn, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	a.mu.Lock()
	*target = append(*target, textTurn(llm.RoleUser, text))
	a.mu.Unlock()
}

func textTurn(role llm.Role, text string) llm.Turn {
	return llm.Turn{Role: role, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: text}}}
}

func toolResult(id, output string, isError bool) llm.Turn {
	return llm.Turn{Role: llm.RoleUser, Content: []llm.ContentBlock{{
		Type: llm.BlockToolResult, ToolUseID: id, IsError: isError,
		Content: []llm.ContentBlock{{Type: llm.BlockText, Text: output}},
	}}}
}

func firstText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func countToolUses(turns []llm.Turn) int {
	total := 0
	for _, turn := range turns {
		total += len(turn.ToolUses())
	}
	return total
}

func usageTotal(usage llm.Usage) int64 {
	return int64(usage.Input + usage.Output + usage.CacheRead + usage.CacheWrite + usage.Reasoning)
}

func send(ctx context.Context, out chan<- Event, event Event) {
	if ctx == nil {
		out <- event
		return
	}
	select {
	case out <- event:
	case <-ctx.Done():
	}
}
