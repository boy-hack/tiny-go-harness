package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"iter"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/boy-hack/tiny-go-harness/compaction"
	"github.com/boy-hack/tiny-go-harness/eval"
	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

const (
	defaultTurns = 100
	defaultReads = 800
)

func main() {
	worker := flag.String("worker", "", "内部参数：在一个新进程中执行 continuation 或 terminal-io")
	attempts := flag.Int("attempts", 5, "每个场景的冷进程样本数")
	output := flag.String("output", "", "JSON 报告路径，默认 benchmark-results/perf-<时间>.json")
	flag.Parse()
	if *worker != "" {
		if err := runWorker(*worker); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *attempts <= 0 {
		fmt.Fprintln(os.Stderr, "attempts 必须大于 0")
		os.Exit(1)
	}
	if err := runSuite(*attempts, *output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runSuite(attempts int, output string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	started := time.Now()
	report := eval.PerfReport{StartedAt: started, Environment: eval.CurrentPerfEnvironment(), Attempts: attempts}
	for _, scenario := range []string{"continuation", "terminal-io"} {
		fmt.Printf(">>> %s：启动 %d 个独立进程样本\n", scenario, attempts)
		samples := make([]eval.PerfSample, 0, attempts)
		for attempt := 0; attempt < attempts; attempt++ {
			sample, err := runColdWorker(executable, scenario)
			if err != nil {
				return fmt.Errorf("%s sample %d: %w", scenario, attempt+1, err)
			}
			samples = append(samples, sample)
			fmt.Printf("  %d: %.2fs，工具 %d 次，RSS %.1f MiB\n", attempt+1,
				float64(sample.DurationMs)/1000, sample.ToolCalls, float64(sample.PeakRSSBytes)/(1<<20))
		}
		if scenario == "continuation" {
			report.Results = append(report.Results, eval.SummarizePerfSamples(
				"agent-continuation", "100 轮历史中的 800 次真实文件读取，模型轨迹固定且无网络。",
				"从新 Agent 创建前到最后 AgentEnd；包含工具执行，不含夹具生成。",
				defaultTurns, defaultReads, 0, samples))
		} else {
			report.Results = append(report.Results, eval.SummarizePerfSamples(
				"terminal-io", "通过真实 bash 工具读取 1 MiB 输出，并经过 Harness 事件与工具结果处理。",
				"从 Agent 创建前到最后 AgentEnd；包含进程创建和输出读取。",
				1, 1, 1<<20, samples))
		}
	}
	report.DurationMs = time.Since(started).Milliseconds()
	if output == "" {
		output = filepath.Join("benchmark-results", "perf-"+time.Now().Format("20060102-150405")+".json")
	}
	if err := eval.WritePerfReport(output, report); err != nil {
		return err
	}
	fmt.Printf("性能报告: %s\n", output)
	return nil
}

func runColdWorker(executable, scenario string) (eval.PerfSample, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "-worker", scenario)
	command.Env = append(os.Environ(), "GOGC=100")
	output, err := command.Output()
	if ctx.Err() != nil {
		return eval.PerfSample{}, ctx.Err()
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return eval.PerfSample{}, fmt.Errorf("%w: %s", err, limitText(string(exitErr.Stderr)))
		}
		return eval.PerfSample{}, err
	}
	var sample eval.PerfSample
	if err := json.Unmarshal(output, &sample); err != nil {
		return eval.PerfSample{}, fmt.Errorf("decode worker result: %w", err)
	}
	return sample, nil
}

func runWorker(scenario string) error {
	root, err := os.MkdirTemp("", "tiny-go-harness-perf-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	var sample eval.PerfSample
	switch scenario {
	case "continuation":
		sample, err = measureContinuation(root)
	case "terminal-io":
		sample, err = measureTerminalIO(root)
	default:
		err = fmt.Errorf("unknown worker %q", scenario)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(sample)
}

func measureContinuation(root string) (eval.PerfSample, error) {
	for index := 0; index < defaultReads; index++ {
		path := filepath.Join(root, fmt.Sprintf("file-%03d.txt", index))
		if err := os.WriteFile(path, []byte(fmt.Sprintf("record %03d\n", index)), 0o644); err != nil {
			return eval.PerfSample{}, err
		}
	}
	model := &continuationProvider{remaining: defaultReads / 8}
	return measureAgent(root, model, defaultTurns, compaction.Elision, 4_000_000, continuationHistory(defaultTurns), defaultReads)
}

func measureTerminalIO(root string) (eval.PerfSample, error) {
	script := "i=0; while [ $i -lt 8192 ]; do printf '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcde\\n'; i=$((i+1)); done"
	if runtime.GOOS == "windows" {
		script = "$text = ('0123456789abcdef' * 7) + '0123456789abcde'; 1..8192 | ForEach-Object { Write-Output $text }"
	}
	model := &scriptProvider{messages: []llm.Message{
		toolMessage("terminal", "bash", fmt.Sprintf(`{"command":%q,"timeout_s":120}`, script)),
		finalMessage("complete"),
	}}
	return measureAgent(root, model, 1, compaction.Window, 1_000_000, nil, 1)
}

func measureAgent(root string, model llm.Provider, historyTurns int, strategy compaction.Kind, contextWindow int, history []llm.Turn, expectedTools int) (eval.PerfSample, error) {
	registry := tools.NewRegistry(tools.NewReadFileTool(root), tools.NewBashTool(root, tools.BashOptions{Timeout: 2 * time.Minute, MaxOutputBytes: 2 << 20}))
	agent, err := harness.New(harness.Config{
		Provider: model, Tools: registry, WorkDir: root, Role: "coder",
		Compaction: strategy, ContextWindow: contextWindow, MaxTurns: defaultReads + 10, History: history,
	}, "continue")
	if err != nil {
		return eval.PerfSample{}, err
	}
	defer agent.Close()
	var before runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	started := time.Now()
	var observer runObserver
	events := agent.Run(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for event := range events {
			switch event := event.(type) {
			case harness.TurnEnd:
				observer.turns++
			case harness.ToolStart:
				observer.calls++
			case harness.ToolEnd:
				observer.toolTime += event.Duration
				if event.IsError {
					observer.failures++
				}
			case harness.CompactEnd:
				observer.compactions++
			case harness.AgentEnd:
				observer.runErr = event.Error
				observer.lastHistory = event.Messages
			}
		}
	}()
	<-done
	if observer.runErr != nil {
		return eval.PerfSample{}, observer.runErr
	}
	toolResults := 0
	for index, turn := range observer.lastHistory {
		if len(history) == 0 || index >= len(history) {
			toolResults += len(turn.ToolResults())
		}
	}
	if toolResults != expectedTools {
		return eval.PerfSample{}, fmt.Errorf("executed %d tools, want %d; turns=%d, failures=%d", toolResults, expectedTools, observer.turns, observer.failures)
	}
	elapsed := time.Since(started)
	var memory runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&memory)
	return eval.PerfSample{
		DurationMs: elapsed.Milliseconds(), HeapAllocBytes: memory.HeapAlloc,
		DeltaHeapBytes: memory.HeapAlloc - before.HeapAlloc,
		PeakRSSBytes:   peakRSS(), Turns: observer.turns, ToolCalls: observer.calls,
		ToolFailures: observer.failures, HistoryTurns: historyTurns,
		ToolDurationMs: observer.toolTime, Compactions: observer.compactions,
	}, nil
}

func continuationHistory(turns int) []llm.Turn {
	history := []llm.Turn{{Role: llm.RoleSystem, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: "Continue the fixed tool-only workload."}}}}
	for index := 0; index < turns; index++ {
		history = append(history,
			llm.Turn{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: fmt.Sprintf("Read batch %d", index)}}},
			llm.Turn{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: strings.Repeat("analysis ", 30)}}},
			llm.Turn{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: fmt.Sprintf("old-%d", index), Name: "read_file", Input: json.RawMessage(`{"path":"old.txt"}`)}}},
			llm.Turn{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.BlockToolResult, ToolUseID: fmt.Sprintf("old-%d", index), Content: []llm.ContentBlock{{Type: llm.BlockText, Text: strings.Repeat("result ", 50)}}}}},
		)
	}
	return history
}

type runObserver struct {
	turns, calls, failures, compactions int
	toolTime                            int64
	runErr                              error
	lastHistory                         []llm.Turn
}

type continuationProvider struct {
	remaining int
}

func (p *continuationProvider) ID() string          { return "deterministic" }
func (p *continuationProvider) SupportsImage() bool { return false }
func (p *continuationProvider) ModelLimits() (int, int) {
	return 128, 4_000_000
}
func (p *continuationProvider) Complete(context.Context, llm.Request) (llm.Message, error) {
	return finalMessage("summary"), nil
}
func (p *continuationProvider) Stream(context.Context, llm.Request) iter.Seq2[llm.Event, error] {
	var message llm.Message
	p.remaining--
	remaining := p.remaining
	if remaining >= 0 {
		index := defaultReads/8 - int(remaining) - 1
		var calls []llm.ContentBlock
		for call := 0; call < 8; call++ {
			calls = append(calls, llm.ContentBlock{Type: llm.BlockToolUse,
				ID: fmt.Sprintf("read-%d", index*8+call), Name: "read_file",
				Input: json.RawMessage(fmt.Sprintf(`{"path":"file-%03d.txt"}`, index*8+call))})
		}
		message = llm.Message{Content: calls, StopReason: llm.StopToolUse, Usage: llm.Usage{Input: 1, Output: 1}}
	} else {
		message = finalMessage("complete")
	}
	return messageEvents(message)
}

type scriptProvider struct {
	messages []llm.Message
	index    int
}

func (p *scriptProvider) ID() string          { return "deterministic" }
func (p *scriptProvider) SupportsImage() bool { return false }
func (p *scriptProvider) ModelLimits() (int, int) {
	return 4096, 1_000_000
}
func (p *scriptProvider) Complete(context.Context, llm.Request) (llm.Message, error) {
	return finalMessage("summary"), nil
}
func (p *scriptProvider) Stream(context.Context, llm.Request) iter.Seq2[llm.Event, error] {
	message := p.messages[p.index]
	p.index++
	return messageEvents(message)
}

func messageEvents(message llm.Message) iter.Seq2[llm.Event, error] {
	return func(yield func(llm.Event, error) bool) {
		if !yield(llm.Event{Type: llm.EventTextDelta, Text: message.Text()}, nil) {
			return
		}
		yield(llm.Event{Type: llm.EventDone, Message: message}, nil)
	}
}

func toolMessage(id, name, arguments string) llm.Message {
	return llm.Message{Content: []llm.ContentBlock{{Type: llm.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(arguments)}}, StopReason: llm.StopToolUse}
}

func finalMessage(text string) llm.Message {
	return llm.Message{Content: []llm.ContentBlock{{Type: llm.BlockText, Text: text}}, StopReason: llm.StopStop}
}

func limitText(text string) string {
	if len(text) > 8192 {
		return text[:8192]
	}
	return text
}
