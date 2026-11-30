package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boy-hack/tiny-go-harness/compaction"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

func TestRunParallelToolsHistoryAndSteering(t *testing.T) {
	registry := tools.NewRegistry()
	registry.Register(echoTool{})
	model := &scripted{
		messages: []llm.Message{
			toolMessage("one", "echo", `{"text":"a"}`),
			toolMessage("two", "echo", `{"text":"b"}`),
			{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}}, StopReason: llm.StopStop},
		},
	}
	agent, err := New(Config{Provider: model, Tools: registry, WorkDir: t.TempDir()}, "start")
	if err != nil {
		t.Fatal(err)
	}
	agent.Steer("change course")
	events := agent.Run(context.Background())
	var sawTool, sawSteer bool
	for event := range events {
		switch event.(type) {
		case ToolEnd:
			sawTool = true
		case AgentEnd:
		}
	}
	history := agent.History()
	for _, turn := range history {
		if strings.Contains(turn.Text(), "change course") {
			sawSteer = true
		}
	}
	if !sawTool || !sawSteer || history[len(history)-1].Text() != "done" {
		t.Fatalf("history = %#v", history)
	}
	if len(model.requests) != 3 {
		t.Fatalf("requests = %d", len(model.requests))
	}
}

func TestRunSteeringWithoutTools(t *testing.T) {
	model := &scripted{messages: []llm.Message{
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "first"}}, StopReason: llm.StopStop},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "after steer"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), WorkDir: t.TempDir()}, "start")
	if err != nil {
		t.Fatal(err)
	}
	agent.Steer("change course")
	for range agent.Run(context.Background()) {
	}
	history := agent.History()
	if history[len(history)-1].Text() != "after steer" {
		t.Fatalf("history = %#v", history)
	}
	sawSteer := false
	for _, turn := range history {
		if turn.Role == llm.RoleUser && strings.Contains(turn.Text(), "change course") {
			sawSteer = true
		}
	}
	if !sawSteer || len(model.requests) != 2 {
		t.Fatalf("steer = %v requests = %d history = %#v", sawSteer, len(model.requests), history)
	}
}

func TestRunDoesNotDropBurstToolEvents(t *testing.T) {
	var calls []llm.ContentBlock
	registry := tools.NewRegistry()
	registry.Register(echoTool{})
	for index := 0; index < 128; index++ {
		calls = append(calls, llm.ContentBlock{Type: llm.BlockToolUse, ID: string(rune(index + 1)), Name: "echo", Input: json.RawMessage(`{}`)})
	}
	model := &scripted{messages: []llm.Message{
		{Content: calls, StopReason: llm.StopToolUse},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: registry, WorkDir: t.TempDir()}, "start")
	if err != nil {
		t.Fatal(err)
	}
	started, ended := 0, 0
	for event := range agent.Run(context.Background()) {
		switch event.(type) {
		case ToolStart:
			started++
		case ToolEnd:
			ended++
		}
	}
	if started != len(calls) || ended != len(calls) {
		t.Fatalf("tool events = %d starts, %d ends; want %d", started, ended, len(calls))
	}
}

func TestRunLimitsConcurrentTools(t *testing.T) {
	const callCount = defaultMaxConcurrentTools + 5
	tool := &concurrencyTool{}
	registry := tools.NewRegistry(tool)
	var calls []llm.ContentBlock
	for index := 0; index < callCount; index++ {
		calls = append(calls, llm.ContentBlock{
			Type: llm.BlockToolUse, ID: string(rune(index + 1)), Name: "concurrency",
			Input: json.RawMessage(`{}`),
		})
	}
	model := &scripted{messages: []llm.Message{
		{Content: calls, StopReason: llm.StopToolUse},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: registry, WorkDir: t.TempDir()}, "start")
	if err != nil {
		t.Fatal(err)
	}
	var runErr error
	for event := range agent.Run(context.Background()) {
		if end, ok := event.(AgentEnd); ok {
			runErr = end.Error
		}
	}
	if runErr != nil {
		t.Fatal(runErr)
	}
	if got := tool.maxActive(); got != defaultMaxConcurrentTools {
		t.Fatalf("maximum concurrent tools = %d, want %d", got, defaultMaxConcurrentTools)
	}
	history := agent.History()
	start := -1
	for index, turn := range history {
		if turn.Role == llm.RoleAssistant && len(turn.ToolUses()) == callCount {
			start = index + 1
			break
		}
	}
	if start < 0 {
		t.Fatal("assistant tool-call turn not found")
	}
	results := history[start : start+callCount]
	if len(results) != callCount {
		t.Fatalf("tool results = %d, want %d", len(results), callCount)
	}
	for index, turn := range results {
		blocks := turn.ToolResults()
		if len(blocks) != 1 || blocks[0].ToolUseID != string(rune(index+1)) {
			t.Fatalf("result %d = %#v", index, blocks)
		}
	}
}

func TestNewRejectsNegativeConcurrentTools(t *testing.T) {
	model := &scripted{}
	_, err := New(Config{Provider: model, MaxConcurrentTools: -1}, "")
	if err == nil {
		t.Fatal("expected negative concurrency limit to be rejected")
	}
}

func TestRunEmitsRetry(t *testing.T) {
	model := &scripted{
		messages:    []llm.Message{{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}}, StopReason: llm.StopStop}},
		retryStream: true,
	}
	agent, err := New(Config{Provider: model, WorkDir: t.TempDir()}, "start")
	if err != nil {
		t.Fatal(err)
	}
	events := agent.Run(context.Background())
	var retried bool
	for event := range events {
		if retry, ok := event.(LLMRetry); ok {
			retried = true
			if retry.Provider != "script" || retry.Attempt != 1 || retry.Status != 500 {
				t.Fatalf("retry = %#v", retry)
			}
		}
	}
	if !retried {
		t.Fatal("LLMRetry was not emitted")
	}
}

func TestCompactAndFollowUp(t *testing.T) {
	model := &scripted{messages: []llm.Message{
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "summary"}}, StopReason: llm.StopStop},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "continued"}}, StopReason: llm.StopStop},
	}, retryComplete: true}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), ContextWindow: compaction.ReserveTokens + 5, MaxTurns: 2}, "")
	if err != nil {
		t.Fatal(err)
	}
	agent.mu.Lock()
	agent.history = append(agent.history, textTurn(llm.RoleUser, strings.Repeat("old ", 20000)))
	agent.mu.Unlock()
	agent.FollowUp("next")
	events := agent.Run(context.Background())
	var compacted, retried bool
	for event := range events {
		if _, ok := event.(CompactEnd); ok {
			compacted = true
		}
		if _, ok := event.(LLMRetry); ok {
			retried = true
		}
	}
	if !compacted || !retried || !strings.Contains(agent.History()[1].Text(), "summary") {
		t.Fatalf("history = %#v", agent.History())
	}
	if agent.History()[1].Role != llm.RoleUser || !strings.Contains(agent.History()[1].Text(), "<summary>") {
		t.Fatalf("summary role = %s text = %s", agent.History()[1].Role, agent.History()[1].Text())
	}
	if model.requests[0].Messages[0].Role != llm.RoleSystem ||
		!strings.Contains(model.requests[0].Messages[0].Text(), "context summarization assistant") ||
		!strings.Contains(model.requests[0].Messages[1].Text(), "## Goal") {
		t.Fatalf("summary request = %s", model.requests[0].Messages[0].Text())
	}
}

func TestMCPToolName(t *testing.T) {
	if got := mcpPublicName("docs", "search"); got != "mcp__docs__search" {
		t.Fatalf("public = %s", got)
	}
	if got := mcpPublicName("file system", "read.file"); got != "mcp__file_system__read_file" {
		t.Fatalf("public = %s", got)
	}
	used := map[string]int{}
	if got := uniqueServerName("docs", 0, used); got != "docs" {
		t.Fatalf("first server = %s", got)
	}
	if got := uniqueServerName("docs", 1, used); got != "docs_2" {
		t.Fatalf("second server = %s", got)
	}
}

func TestNewUsesProviderWindowAndCustomSystemPrompt(t *testing.T) {
	model := &scripted{messages: []llm.Message{{StopReason: llm.StopStop}}}
	agent, err := New(Config{
		Provider: model, Tools: tools.NewRegistry(), WorkDir: t.TempDir(),
		SystemPrompt: "Custom system prompt", ExtraInstructions: "Extra rule",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if agent.cfg.ContextWindow != 128000 {
		t.Fatalf("window = %d", agent.cfg.ContextWindow)
	}
	system := agent.History()[0].Text()
	if !strings.Contains(system, "Custom system prompt") || !strings.Contains(system, "Extra rule") {
		t.Fatalf("system = %q", system)
	}
	if strings.Contains(system, "## instruction\nInspect before") {
		t.Fatalf("custom prompt included default instruction: %q", system)
	}
}

func TestRunEmitsFinalResponseBeforeAgentEnd(t *testing.T) {
	model := &scripted{messages: []llm.Message{
		toolMessage("one", "echo", `{"text":"tool"}`),
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "final answer"}}, StopReason: llm.StopStop},
	}}
	registry := tools.NewRegistry(echoTool{})
	agent, err := New(Config{Provider: model, Tools: registry, WorkDir: t.TempDir()}, "start")
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	var final FinalResponse
	for event := range agent.Run(context.Background()) {
		switch event := event.(type) {
		case FinalResponse:
			final = event
			order = append(order, "final")
		case AgentEnd:
			order = append(order, "end")
		}
	}
	if final.Text != "final answer" || final.Message.Text() != "final answer" {
		t.Fatalf("final = %#v", final)
	}
	if len(order) != 2 || order[0] != "final" || order[1] != "end" {
		t.Fatalf("order = %#v", order)
	}
}

func TestRunCancelUnblocksWhenEventsUnconsumed(t *testing.T) {
	var calls []llm.ContentBlock
	registry := tools.NewRegistry(echoTool{})
	for index := 0; index < 100; index++ {
		calls = append(calls, llm.ContentBlock{
			Type: llm.BlockToolUse, ID: string(rune(index + 1)), Name: "echo", Input: json.RawMessage(`{}`),
		})
	}
	model := &scripted{messages: []llm.Message{
		{Content: calls, StopReason: llm.StopToolUse},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: registry, WorkDir: t.TempDir()}, "start")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	events := agent.Run(ctx)
	time.Sleep(30 * time.Millisecond)
	cancel()
	done := make(chan struct{})
	go func() {
		for range events {
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("agent goroutine deadlocked after context cancellation with unconsumed channel")
	}
}

func TestRunTwiceDoesNotDuplicateUserPrompt(t *testing.T) {
	model := &scripted{messages: []llm.Message{
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "first"}}, StopReason: llm.StopStop},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "second"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), WorkDir: t.TempDir()}, "initial task")
	if err != nil {
		t.Fatal(err)
	}
	for range agent.Run(context.Background()) {
	}
	agent.FollowUp("next task")
	for range agent.Run(context.Background()) {
	}
	count := 0
	for _, turn := range agent.History() {
		if turn.Role == llm.RoleUser && turn.Text() == "initial task" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("initial userPrompt count = %d, want 1", count)
	}
}

func TestCompactStartEmittedBeforeSummarizeAndCompactEnd(t *testing.T) {
	model := &scripted{messages: []llm.Message{
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "summary"}}, StopReason: llm.StopStop},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "continued"}}, StopReason: llm.StopStop},
	}, retryComplete: true}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), ContextWindow: compaction.ReserveTokens + 5, MaxTurns: 2}, "")
	if err != nil {
		t.Fatal(err)
	}
	agent.mu.Lock()
	agent.history = append(agent.history, textTurn(llm.RoleUser, strings.Repeat("old ", 20000)))
	agent.mu.Unlock()
	var order []string
	for event := range agent.Run(context.Background()) {
		switch event.(type) {
		case CompactStart:
			order = append(order, "start")
		case LLMRetry:
			order = append(order, "retry")
		case CompactEnd:
			order = append(order, "end")
		}
	}
	if len(order) != 3 || order[0] != "start" || order[1] != "retry" || order[2] != "end" {
		t.Fatalf("compaction event order = %v, want [start retry end]", order)
	}
}

func TestSubagentDefaultsToCoderRole(t *testing.T) {
	model := &scripted{messages: []llm.Message{
		toolMessage("sub1", "agent", `{"mode":"spawn","prompt":"say hi"}`),
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "hi from child"}}, StopReason: llm.StopStop},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "parent done"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(), WorkDir: t.TempDir()}, "delegate")
	if err != nil {
		t.Fatal(err)
	}
	var toolEnd ToolEnd
	for event := range agent.Run(context.Background()) {
		if end, ok := event.(ToolEnd); ok {
			toolEnd = end
		}
	}
	if toolEnd.IsError || toolEnd.Output != "hi from child" {
		t.Fatalf("subagent result = %#v", toolEnd)
	}
}

func TestInvalidToolArgumentsPropagatedWithoutExecuting(t *testing.T) {
	executed := false
	tool := &flagTool{name: "read_file", onRun: func() (string, error) {
		executed = true
		return "should not run", nil
	}}
	model := &scripted{messages: []llm.Message{
		{
			StopReason: llm.StopToolUse,
			Content: []llm.ContentBlock{{
				Type:           llm.BlockToolUse,
				ID:             "bad1",
				Name:           "read_file",
				ArgumentsError: "tool arguments were not a JSON object: {bad",
			}},
		},
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "recovered"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(tool), WorkDir: t.TempDir()}, "read")
	if err != nil {
		t.Fatal(err)
	}
	var toolEnd ToolEnd
	for event := range agent.Run(context.Background()) {
		if end, ok := event.(ToolEnd); ok {
			toolEnd = end
		}
	}
	if executed {
		t.Fatal("tool should not execute when ArgumentsError is set")
	}
	if !toolEnd.IsError || !strings.Contains(toolEnd.Output, "tool arguments were not a JSON object: {bad") {
		t.Fatalf("toolEnd = %#v", toolEnd)
	}
}

func TestRecoveryHintOnlyAppliedOnToolErrors(t *testing.T) {
	okTool := &flagTool{name: "read_file", onRun: func() (string, error) {
		return "source mentions: does not exist and old_text not found", nil
	}}
	model := &scripted{messages: []llm.Message{
		toolMessage("ok1", "read_file", `{}`),
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "done"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(okTool), WorkDir: t.TempDir()}, "read")
	if err != nil {
		t.Fatal(err)
	}
	var toolEnd ToolEnd
	for event := range agent.Run(context.Background()) {
		if end, ok := event.(ToolEnd); ok {
			toolEnd = end
		}
	}
	if toolEnd.IsError {
		t.Fatalf("expected non-error tool result, got %#v", toolEnd)
	}
	if strings.Contains(toolEnd.Output, "[recovery hint]") {
		t.Fatalf("unexpected recovery hint on successful tool output: %q", toolEnd.Output)
	}
}

func TestErrMaxTurnsReachedSentinel(t *testing.T) {
	model := &scripted{messages: []llm.Message{
		toolMessage("t1", "echo", `{}`),
	}}
	agent, err := New(Config{Provider: model, Tools: tools.NewRegistry(echoTool{}), MaxTurns: 1, WorkDir: t.TempDir()}, "go")
	if err != nil {
		t.Fatal(err)
	}
	var endErr error
	for event := range agent.Run(context.Background()) {
		if end, ok := event.(AgentEnd); ok {
			endErr = end.Error
		}
	}
	if !errors.Is(endErr, ErrMaxTurnsReached) {
		t.Fatalf("expected ErrMaxTurnsReached, got %v", endErr)
	}
}

func TestLoopDetectionHooksAndTraceRecording(t *testing.T) {
	var traceBuf bytes.Buffer
	var beforeModelTurns []int
	var afterCalls []string
	blockedCalled := false
	reg := tools.NewRegistry(
		echoTool{},
		&flagTool{name: "blocked_tool", onRun: func() (string, error) {
			blockedCalled = true
			return "should not run", nil
		}},
	)
	model := &scripted{messages: []llm.Message{
		toolMessage("c1", "echo", `{"x": 1}`),
		toolMessage("c2", "echo", `{"x":1}`),
		toolMessage("c3", "blocked_tool", `{}`),
		{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "finished"}}, StopReason: llm.StopStop},
	}}
	agent, err := New(Config{
		Provider:             model,
		Tools:                reg,
		WorkDir:              t.TempDir(),
		MaxRepeatedToolCalls: 2,
		TraceWriter:          &traceBuf,
		Hooks: Hooks{
			BeforeModelCall: func(_ context.Context, turn int, _ *llm.Request) {
				beforeModelTurns = append(beforeModelTurns, turn)
			},
			BeforeToolCall: func(_ context.Context, call tools.ToolCall) error {
				if call.Name == "blocked_tool" {
					return errors.New("denied by policy hook")
				}
				return nil
			},
			AfterToolCall: func(_ context.Context, call tools.ToolCall, _ tools.ToolResult, _ time.Duration) {
				afterCalls = append(afterCalls, call.Name)
			},
		},
	}, "start")
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()

	var loopEvent LoopDetected
	var sawLoop bool
	var blockedOut string
	for event := range agent.Run(context.Background()) {
		switch e := event.(type) {
		case LoopDetected:
			sawLoop = true
			loopEvent = e
		case ToolEnd:
			if e.Name == "blocked_tool" {
				blockedOut = e.Output
			}
		}
	}
	if !sawLoop || loopEvent.Tool != "echo" || loopEvent.Count != 2 {
		t.Fatalf("loop event = %v %#v", sawLoop, loopEvent)
	}
	if blockedCalled || !strings.Contains(blockedOut, "denied by policy hook") {
		t.Fatalf("BeforeToolCall hook failed: called=%v out=%q", blockedCalled, blockedOut)
	}
	if len(beforeModelTurns) != 4 || len(afterCalls) != 3 {
		t.Fatalf("hooks counts: beforeModel=%v afterTool=%v", beforeModelTurns, afterCalls)
	}
	sawSteer := false
	for _, turn := range agent.History() {
		if turn.Role == llm.RoleUser && strings.Contains(turn.Text(), "[loop detector]") {
			sawSteer = true
		}
	}
	if !sawSteer {
		t.Fatal("expected loop detector steering turn in history")
	}
	lines := strings.Split(strings.TrimSpace(traceBuf.String()), "\n")
	if len(lines) < 5 {
		t.Fatalf("expected JSONL trace lines, got %d:\n%s", len(lines), traceBuf.String())
	}
	foundLoopLine := false
	for _, line := range lines {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSONL trace line %q: %v", line, err)
		}
		if rec["type"] == "loop_detected" {
			foundLoopLine = true
		}
	}
	if !foundLoopLine {
		t.Fatalf("trace missing loop_detected record:\n%s", traceBuf.String())
	}
}

type scripted struct {
	mu            sync.Mutex
	messages      []llm.Message
	requests      []llm.Request
	retryStream   bool
	retryComplete bool
}

func (s *scripted) ID() string          { return "script" }
func (s *scripted) SupportsImage() bool { return false }
func (s *scripted) ModelLimits() (int, int) {
	return 4096, 128000
}
func (s *scripted) Complete(_ context.Context, req llm.Request) (llm.Message, error) {
	if s.retryComplete {
		notifyRetry(req)
	}
	return s.next(req), nil
}
func (s *scripted) Stream(_ context.Context, req llm.Request) iter.Seq2[llm.Event, error] {
	if s.retryStream {
		notifyRetry(req)
	}
	msg := s.next(req)
	return func(yield func(llm.Event, error) bool) {
		yield(llm.Event{Type: llm.EventTextDelta, Text: msg.Text()}, nil)
		yield(llm.Event{Type: llm.EventDone, Message: msg}, nil)
	}
}

func notifyRetry(req llm.Request) {
	if req.OnRetry != nil {
		req.OnRetry(llm.RetryInfo{Provider: "script", Attempt: 1, Max: 2, Delay: time.Second, Error: "temporary", Status: 500})
	}
}
func (s *scripted) next(req llm.Request) llm.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	index := len(s.requests) - 1
	if index >= len(s.messages) {
		return llm.Message{StopReason: llm.StopError, Error: "no scripted message"}
	}
	return s.messages[index]
}

type echoTool struct{}

func (echoTool) Name() string { return "echo" }
func (echoTool) Definition() tools.Tool {
	return tools.Tool{Name: "echo", Parameters: tools.ObjectSchema(nil, nil)}
}

type concurrencyTool struct {
	mu     sync.Mutex
	active int
	peak   int
}

func (t *concurrencyTool) Name() string { return "concurrency" }
func (t *concurrencyTool) Definition() tools.Tool {
	return tools.Tool{Name: t.Name(), Parameters: tools.ObjectSchema(nil, nil)}
}
func (t *concurrencyTool) Execute(context.Context, json.RawMessage) (string, error) {
	t.mu.Lock()
	t.active++
	t.peak = max(t.peak, t.active)
	t.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	t.mu.Lock()
	t.active--
	t.mu.Unlock()
	return "ok", nil
}
func (t *concurrencyTool) maxActive() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.peak
}
func (echoTool) Execute(context.Context, json.RawMessage) (string, error) {
	time.Sleep(10 * time.Millisecond)
	return "ok", nil
}

type flagTool struct {
	name  string
	onRun func() (string, error)
}

func (f *flagTool) Name() string { return f.name }
func (f *flagTool) Definition() tools.Tool {
	return tools.Tool{Name: f.name, Parameters: tools.ObjectSchema(nil, nil)}
}
func (f *flagTool) Execute(context.Context, json.RawMessage) (string, error) {
	return f.onRun()
}

func toolMessage(id, name, args string) llm.Message {
	return llm.Message{
		StopReason: llm.StopToolUse,
		Content: []llm.ContentBlock{{
			Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(args),
		}},
	}
}
