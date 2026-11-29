package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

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
	defaultTimeout            = 120 * time.Second
	defaultMaxConcurrentTools = 10
)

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
	// MaxConcurrentTools limits simultaneous tool calls within one turn.
	// Zero uses the default of 10.
	MaxConcurrentTools int
	History            []llm.Turn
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
	mu         sync.Mutex
	usage      llm.Usage
	steer      []llm.Turn
	follow     []llm.Turn
	history    []llm.Turn
	userPrompt string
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
	if cfg.MaxConcurrentTools == 0 {
		cfg.MaxConcurrentTools = defaultMaxConcurrentTools
	}
	if cfg.MaxConcurrentTools < 0 {
		return nil, errors.New("harness max concurrent tools must be positive")
	}
	algo, err := compaction.Open(cfg.Compaction)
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
	agent := &Agent{cfg: &cfg, compact: algo, userPrompt: userPrompt}

	if cfg.Skills != nil {
		cfg.Tools.Register(tools.NewReadSkillTool(cfg.Skills))
	}
	cfg.Tools.Register(tools.NewAgentTool(agent.runAgentTool))

	if err := attachMCP(context.Background(), cfg.Tools, cfg.Servers); err != nil {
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
	return closeMCP(a.cfg.Servers)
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

// Run executes the model/tool loop. Consume events until the channel closes.
func (a *Agent) Run(ctx context.Context) <-chan Event {
	a.mu.Lock()
	if strings.TrimSpace(a.userPrompt) != "" {
		a.history = append(a.history, textTurn(llm.RoleUser, a.userPrompt))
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
	send(out, AgentStart{})
	var err error
	recovered := false
	var final llm.Message

	for turn := 1; turn <= a.cfg.MaxTurns; turn++ {
		send(out, TurnStart{Index: turn})
		a.prepare(ctx, out)
		msg, streamErr := a.stream(ctx, out)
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
		send(out, MessageEnd{Message: msg})
		if msg.StopReason == llm.StopError || msg.StopReason == llm.StopAborted {
			err = errors.New(firstText(msg.Error, string(msg.StopReason)))
			send(out, TurnEnd{Message: msg})
			break
		}
		calls := msg.ToolCalls()
		if len(calls) == 0 {
			final = msg
			send(out, TurnEnd{Message: msg})
			if !a.drain(false) {
				break
			}
			continue
		}
		if turn == a.cfg.MaxTurns {
			err = fmt.Errorf("reached %d turns", a.cfg.MaxTurns)
			break
		}
		results := a.execute(ctx, out, calls, msg.StopReason == llm.StopLength)
		a.append(results...)
		send(out, TurnEnd{Message: msg, Results: results})
		a.drain(true)
	}
	send(out, FinalResponse{Message: final, Text: final.Text()})
	send(out, AgentEnd{Messages: a.History(), Cost: a.Stats(), Error: err})
}

func (a *Agent) prepare(ctx context.Context, out chan<- Event) {
	a.compactHistory(ctx, out, false)
}

func (a *Agent) stream(ctx context.Context, out chan<- Event) (llm.Message, error) {
	callCtx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	a.mu.Lock()
	req := llm.Request{
		Messages: append([]llm.Turn(nil), a.history...),
		Tools:    a.cfg.Tools.GetAvailableTools(),
		Thinking: a.cfg.Thinking, ReasoningEffort: a.cfg.ReasoningEffort,
	}
	provider := a.cfg.Provider
	a.mu.Unlock()
	req.OnRetry = retryObserver(ctx, out)
	send(out, MessageStart{Message: llm.Turn{Role: llm.RoleAssistant}})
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
		send(out, MessageUpdate{Delta: event})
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
	a.mu.Unlock()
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
				send(out, ToolStart{ID: call.ID, Name: call.Name, Args: string(call.Arguments)})
				result := a.cfg.Tools.Execute(ctx, call)
				result.Output = recoveryHint(call.Name, result.Output)
				send(out, ToolEnd{ID: call.ID, Name: call.Name, Output: result.Output, IsError: result.IsError, Duration: time.Since(started).Milliseconds()})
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
	a.mu.Unlock()
	result, err := a.compact.Apply(context.WithValue(ctx, retryEventsKey{}, out), compaction.Request{
		History: history, Window: window, Overflow: overflow, Summarize: a.summarize,
	})
	if err != nil || !result.Changed {
		return false
	}
	a.mu.Lock()
	a.history = result.History
	a.mu.Unlock()
	send(out, CompactStart{Tokens: compaction.Tokens(history)})
	send(out, CompactEnd{Summary: result.Summary, Kept: len(result.History)})
	return true
}

func (a *Agent) summarize(ctx context.Context, system, user string, maxTokens int) (string, string, error) {
	msg, err := a.cfg.Provider.Complete(ctx, llm.Request{
		Messages:  []llm.Turn{textTurn(llm.RoleSystem, system), textTurn(llm.RoleUser, user)},
		MaxTokens: maxTokens,
		OnRetry:   retryObserver(ctx, retryEvents(ctx)),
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

func retryObserver(ctx context.Context, out chan<- Event) func(llm.RetryInfo) {
	return func(info llm.RetryInfo) {

		if out != nil {
			send(out, LLMRetry{
				Provider: info.Provider, Attempt: info.Attempt, Max: info.Max,
				Delay: info.Delay, Error: info.Error, Status: info.Status,
			})
		}
	}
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

func send(out chan<- Event, event Event) {
	out <- event
}
