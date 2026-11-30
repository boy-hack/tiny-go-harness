package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

const defaultMaxRepeatedToolCalls = 3

// Hooks allows callers to observe or intercept model and tool execution.
// Returning a non-nil error from BeforeToolCall blocks execution of that tool
// call and returns the error message to the model as a tool error result.
type Hooks struct {
	BeforeModelCall func(ctx context.Context, turn int, req *llm.Request)
	BeforeToolCall  func(ctx context.Context, call tools.ToolCall) error
	AfterToolCall   func(ctx context.Context, call tools.ToolCall, result tools.ToolResult, duration time.Duration)
}

type traceRecord struct {
	Timestamp string `json:"ts"`
	Type      string `json:"type"`
	Data      any    `json:"data,omitempty"`
}

type traceSink struct {
	mu     sync.Mutex
	writer io.Writer
	closer io.Closer
}

func newTraceSink(path string, writer io.Writer) (*traceSink, error) {
	if writer != nil {
		return &traceSink{writer: writer}, nil
	}
	if path == "" {
		return nil, nil
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create trace directory: %w", err)
		}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open trace file: %w", err)
	}
	return &traceSink{writer: file, closer: file}, nil
}

func (s *traceSink) Record(event Event) {
	if s == nil || s.writer == nil {
		return
	}
	// Skip high-frequency token deltas so JSONL traces stay compact and readable.
	if _, isDelta := event.(MessageUpdate); isDelta {
		return
	}
	rec := traceRecord{
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Type:      eventTypeName(event),
		Data:      tracePayload(event),
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line = append(line, '\n')
	s.mu.Lock()
	_, _ = s.writer.Write(line)
	s.mu.Unlock()
}

func (s *traceSink) Close() error {
	if s == nil || s.closer == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.closer.Close()
	s.closer = nil
	return err
}

func eventTypeName(event Event) string {
	switch event.(type) {
	case AgentStart:
		return "agent_start"
	case AgentEnd:
		return "agent_end"
	case FinalResponse:
		return "final_response"
	case TurnStart:
		return "turn_start"
	case TurnEnd:
		return "turn_end"
	case MessageStart:
		return "message_start"
	case MessageEnd:
		return "message_end"
	case LLMRetry:
		return "llm_retry"
	case ToolStart:
		return "tool_start"
	case ToolEnd:
		return "tool_end"
	case CompactStart:
		return "compact_start"
	case CompactEnd:
		return "compact_end"
	case LoopDetected:
		return "loop_detected"
	case GoalUpdate:
		return "goal_update"
	case GoalContinuation:
		return "goal_continuation"
	case GoalCompleted:
		return "goal_completed"
	case GoalPaused:
		return "goal_paused"
	case GoalBlocked:
		return "goal_blocked"
	case GoalBudgetExhausted:
		return "goal_budget_exhausted"
	default:
		return fmt.Sprintf("%T", event)
	}
}

func tracePayload(event Event) any {
	switch e := event.(type) {
	case AgentEnd:
		out := map[string]any{"cost": e.Cost, "messages": len(e.Messages)}
		if e.Error != nil {
			out["error"] = e.Error.Error()
		}
		return out
	case FinalResponse:
		return map[string]any{"text": e.Text}
	case MessageEnd:
		return map[string]any{"stop_reason": e.Message.StopReason, "usage": e.Message.Usage, "tool_calls": len(e.Message.ToolUses())}
	case TurnEnd:
		return map[string]any{"stop_reason": e.Message.StopReason, "results": len(e.Results)}
	default:
		return event
	}
}

type loopTracker struct {
	limit  int
	counts map[string]int
}

func newLoopTracker(limit int) *loopTracker {
	return &loopTracker{limit: limit, counts: map[string]int{}}
}

func (l *loopTracker) Observe(call tools.ToolCall) (count int, triggered bool) {
	if l == nil || l.limit <= 0 {
		return 0, false
	}
	key := callSignature(call.Name, call.Arguments)
	l.counts[key]++
	c := l.counts[key]
	return c, c >= l.limit
}

func callSignature(name string, args json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, args); err == nil {
		return name + ":" + buf.String()
	}
	return name + ":" + string(args)
}
