// Package eval runs reproducible, outcome-based benchmarks for the harness.
package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

const (
	DefaultMaxTurns      = 20
	defaultScriptTimeout = 2 * time.Minute
	maxValidationOutput  = 16 << 10
)

// File describes a UTF-8 fixture written before the agent starts.
type File struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// TestCase defines an isolated task and its objective validation command.
type TestCase struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Files           []File        `json:"files,omitempty"`
	TaskPrompt      string        `json:"task_prompt"`
	ValidateCommand []string      `json:"validate_command"`
	ValidateScript  string        `json:"validate_script,omitempty"`
	MaxTurns        int           `json:"max_turns,omitempty"`
	Timeout         time.Duration `json:"timeout,omitempty"`
	ValidateTimeout time.Duration `json:"validate_timeout,omitempty"`
}

// Usage contains the token counts returned by the provider.
type Usage struct {
	Input            int     `json:"input"`
	Output           int     `json:"output"`
	CacheRead        int     `json:"cache_read"`
	CacheWrite       int     `json:"cache_write"`
	Reasoning        int     `json:"reasoning"`
	Total            int     `json:"total"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
	CacheServedRatio float64 `json:"cache_served_ratio"`
}

// ToolMetric records both invocation count and execution time for one tool.
type ToolMetric struct {
	Name       string `json:"name"`
	Calls      int    `json:"calls"`
	Failures   int    `json:"failures"`
	DurationMs int64  `json:"duration_ms"`
}

// RecoveryMetrics measures work after the first failed tool call.
type RecoveryMetrics struct {
	Turns      int   `json:"turns"`
	Tokens     int   `json:"tokens"`
	DurationMs int64 `json:"duration_ms"`
}

// TestResult is the complete outcome and resource profile of one case.
type TestResult struct {
	TestCaseID       string          `json:"test_case_id"`
	Name             string          `json:"name"`
	Passed           bool            `json:"passed"`
	Stage            string          `json:"stage"`
	Error            string          `json:"error,omitempty"`
	WorkDir          string          `json:"work_dir"`
	DurationMs       int64           `json:"duration_ms"`
	AgentDurationMs  int64           `json:"agent_duration_ms"`
	ValidationMs     int64           `json:"validation_duration_ms"`
	Turns            int             `json:"turns"`
	Usage            Usage           `json:"usage"`
	ToolCalls        int             `json:"tool_calls"`
	ToolFailures     int             `json:"tool_failures"`
	ToolDurationMs   int64           `json:"tool_duration_ms"`
	Tools            []ToolMetric    `json:"tools"`
	LLMRetries       int             `json:"llm_retries"`
	Compactions      int             `json:"compactions"`
	Recovery         RecoveryMetrics `json:"recovery"`
	FinalResponse    string          `json:"final_response,omitempty"`
	ValidationOutput string          `json:"validation_output,omitempty"`
}

// SuiteReport aggregates a serial benchmark run.
type SuiteReport struct {
	Model        string       `json:"model"`
	StartedAt    time.Time    `json:"started_at"`
	DurationMs   int64        `json:"duration_ms"`
	Total        int          `json:"total"`
	Passed       int          `json:"passed"`
	Failed       int          `json:"failed"`
	PassRate     float64      `json:"pass_rate"`
	Usage        Usage        `json:"usage"`
	Turns        int          `json:"turns"`
	ToolCalls    int          `json:"tool_calls"`
	ToolFailures int          `json:"tool_failures"`
	LLMRetries   int          `json:"llm_retries"`
	Compactions  int          `json:"compactions"`
	Results      []TestResult `json:"results"`
}

// Runner executes cases serially with isolated agents and workspaces.
type Runner struct {
	Model       string
	NewProvider func() llm.Provider
	WorkRoot    string
	KeepWorkDir bool
	OnStart     func(TestCase)
	OnResult    func(TestResult)
}

// RunSuite executes every case even when an earlier case fails.
func (r Runner) RunSuite(ctx context.Context, cases []TestCase) SuiteReport {
	started := time.Now()
	report := SuiteReport{Model: r.Model, StartedAt: started, Total: len(cases)}
	for _, testCase := range cases {
		if r.OnStart != nil {
			r.OnStart(testCase)
		}
		result := r.runTest(ctx, testCase)
		if r.OnResult != nil {
			r.OnResult(result)
		}
		report.Results = append(report.Results, result)
		if result.Passed {
			report.Passed++
		} else {
			report.Failed++
		}
		report.Usage = addUsage(report.Usage, result.Usage)
		report.Turns += result.Turns
		report.ToolCalls += result.ToolCalls
		report.ToolFailures += result.ToolFailures
		report.LLMRetries += result.LLMRetries
		report.Compactions += result.Compactions
	}
	if report.Total > 0 {
		report.PassRate = float64(report.Passed) / float64(report.Total)
	}
	report.DurationMs = time.Since(started).Milliseconds()
	return report
}

// WriteReport saves a report without placing it inside an agent workspace.
func WriteReport(path string, report SuiteReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode benchmark report: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write benchmark report: %w", err)
	}
	return nil
}

// DefaultSuite contains tasks whose success is determined by Go tests.
func DefaultSuite() []TestCase {
	return []TestCase{
		{
			ID:   "config_edit",
			Name: "修改 JSON 配置并通过测试",
			Files: []File{
				{Path: "go.mod", Content: "module bench/config\n\ngo 1.26.0\n"},
				{Path: "config.json", Content: "{\"name\":\"tiny-go-harness\",\"version\":\"v1.0.0\"}\n"},
				{Path: "config_test.go", Content: `package config

import (
	"encoding/json"
	"os"
	"testing"
)

func TestVersion(t *testing.T) {
	data, err := os.ReadFile("config.json")
	if err != nil {
		t.Fatal(err)
	}
	var config struct{ Version string ` + "`json:\"version\"`" + ` }
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if config.Version != "v2.0.0" {
		t.Fatalf("version = %q, want v2.0.0", config.Version)
	}
}
`},
			},
			TaskPrompt:      "当前目录有 config.json。使用 edit_file 将 version 从 v1.0.0 改为 v2.0.0，只修改这个值，完成后不要运行测试。",
			ValidateCommand: []string{"go", "test", "./..."},
			MaxTurns:        10,
		},
		{
			ID:   "code_generation",
			Name: "阅读 Go 代码并生成有效单元测试",
			Files: []File{
				{Path: "go.mod", Content: "module bench/math\n\ngo 1.26.0\n"},
				{Path: "math.go", Content: "package math\n\nfunc Multiply(a, b int) int {\n\treturn a * b\n}\n"},
				{Path: "contract_test.go", Content: `package math

import (
	"os"
	"strings"
	"testing"
)

func TestContractMultiply(t *testing.T) {
	if got := Multiply(6, 7); got != 42 {
		t.Fatalf("Multiply(6, 7) = %d", got)
	}
}

func TestAgentWroteTests(t *testing.T) {
	data, err := os.ReadFile("math_test.go")
	if err != nil {
		t.Fatal("math_test.go was not created")
	}
	if !strings.Contains(string(data), "func Test") {
		t.Fatal("math_test.go has no test function")
	}
}
`},
			},
			TaskPrompt:      "阅读 math.go，在 math_test.go 中编写 Multiply 的表驱动单元测试，至少覆盖正数、负数和零。不要修改已有文件，完成后不要运行测试。",
			ValidateCommand: []string{"go", "test", "./..."},
			MaxTurns:        12,
		},
	}
}

func (r Runner) runTest(parent context.Context, testCase TestCase) (result TestResult) {
	started := time.Now()
	result = TestResult{TestCaseID: testCase.ID, Name: testCase.Name, Stage: "setup"}
	defer func() { result.DurationMs = time.Since(started).Milliseconds() }()
	if err := validateCase(testCase); err != nil {
		result.Error = err.Error()
		return result
	}
	workDir, err := r.createWorkDir(testCase.ID)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.WorkDir = workDir
	if !r.KeepWorkDir {
		defer func() {
			if result.Passed {
				_ = os.RemoveAll(workDir)
				result.WorkDir = ""
			}
		}()
	}
	if err := writeFixtures(workDir, testCase.Files); err != nil {
		result.Error = err.Error()
		return result
	}
	if r.NewProvider == nil {
		result.Error = "benchmark provider factory is required"
		return result
	}
	model := r.NewProvider()
	if model == nil {
		result.Error = "benchmark provider factory returned nil"
		return result
	}
	maxTurns := testCase.MaxTurns
	if maxTurns == 0 {
		maxTurns = DefaultMaxTurns
	}
	agent, err := harness.New(harness.Config{
		Provider: model,
		Tools:    tools.NewRegistry(tools.Local(workDir)...),
		WorkDir:  workDir,
		MaxTurns: maxTurns,
		Role:     "coder",
	}, testCase.TaskPrompt)
	if err != nil {
		result.Error = fmt.Sprintf("initialize agent: %v", err)
		return result
	}
	defer agent.Close()
	timeout := testCase.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	observer := newObserver()
	agentStarted := time.Now()
	var usage llm.Usage
	for event := range agent.Run(ctx) {
		if end, ok := event.(harness.AgentEnd); ok {
			usage = end.Cost
		}
		observer.observe(event)
	}
	result.AgentDurationMs = time.Since(agentStarted).Milliseconds()
	observer.apply(&result)
	result.Usage = newUsage(usage)
	if observer.runErr != nil || ctx.Err() != nil {
		result.Stage = "agent"
		if observer.runErr != nil {
			result.Error = observer.runErr.Error()
		} else {
			result.Error = ctx.Err().Error()
		}
		return result
	}
	result.Stage = "validation"
	validationStarted := time.Now()
	output, err := runValidation(ctx, workDir, testCase)
	result.ValidationMs = time.Since(validationStarted).Milliseconds()
	result.ValidationOutput = output
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Passed = true
	result.Stage = "passed"
	return result
}

func validateCase(testCase TestCase) error {
	if !validCaseID(testCase.ID) {
		return fmt.Errorf("invalid test case ID %q: use letters, digits, dot, underscore, or hyphen", testCase.ID)
	}
	if strings.TrimSpace(testCase.TaskPrompt) == "" {
		return errors.New("task prompt is required")
	}
	if len(testCase.ValidateCommand) > 0 && testCase.ValidateScript != "" {
		return errors.New("set either validate_command or validate_script, not both")
	}
	if len(testCase.ValidateCommand) == 0 && strings.TrimSpace(testCase.ValidateScript) == "" {
		return errors.New("validation command is required")
	}
	if testCase.MaxTurns < 0 {
		return errors.New("max turns cannot be negative")
	}
	return nil
}

func validCaseID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	for _, char := range id {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' ||
			char >= '0' && char <= '9' || char == '-' || char == '_' || char == '.' {
			continue
		}
		return false
	}
	return true
}

func (r Runner) createWorkDir(id string) (string, error) {
	root := r.WorkRoot
	if root == "" {
		root = filepath.Join(os.TempDir(), "tiny-go-harness-bench")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", fmt.Errorf("create benchmark root: %w", err)
	}
	workDir, err := os.MkdirTemp(root, id+"-")
	if err != nil {
		return "", fmt.Errorf("create isolated workspace: %w", err)
	}
	return workDir, nil
}

func writeFixtures(root string, files []File) error {
	for _, file := range files {
		if file.Path == "" || filepath.IsAbs(file.Path) {
			return fmt.Errorf("fixture path %q must be relative", file.Path)
		}
		path := filepath.Join(root, filepath.FromSlash(file.Path))
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("fixture path %q escapes workspace", file.Path)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("create fixture directory: %w", err)
		}
		if err := os.WriteFile(path, []byte(file.Content), 0o644); err != nil {
			return fmt.Errorf("write fixture %s: %w", file.Path, err)
		}
	}
	return nil
}

func runValidation(ctx context.Context, workDir string, testCase TestCase) (string, error) {
	timeout := testCase.ValidateTimeout
	if timeout <= 0 {
		timeout = defaultScriptTimeout
	}
	commandCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var command *exec.Cmd
	if len(testCase.ValidateCommand) > 0 {
		command = exec.CommandContext(commandCtx, testCase.ValidateCommand[0], testCase.ValidateCommand[1:]...)
	} else if runtime.GOOS == "windows" {
		command = exec.CommandContext(commandCtx, "powershell.exe", "-NoProfile", "-Command", testCase.ValidateScript)
	} else {
		command = exec.CommandContext(commandCtx, "sh", "-c", testCase.ValidateScript)
	}
	command.Dir = workDir
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	err := command.Run()
	text := limitOutput(output.String())
	if commandCtx.Err() != nil {
		return text, fmt.Errorf("validation failed: %w", commandCtx.Err())
	}
	if err != nil {
		return text, fmt.Errorf("validation failed: %w", err)
	}
	return text, nil
}

func limitOutput(output string) string {
	output = strings.TrimSpace(output)
	if len(output) <= maxValidationOutput {
		return output
	}
	return output[:maxValidationOutput] + "\n...[output truncated]"
}

type observer struct {
	turns       int
	calls       int
	failures    int
	toolTime    int64
	retries     int
	compactions int
	tools       map[string]*ToolMetric
	order       []string
	firstFailAt time.Time
	failedTurn  int
	recovery    RecoveryMetrics
	final       string
	runErr      error
}

func newObserver() *observer {
	return &observer{tools: make(map[string]*ToolMetric)}
}

func (o *observer) observe(event harness.Event) {
	switch event := event.(type) {
	case harness.TurnEnd:
		o.turns++
		usage := newUsage(event.Message.Usage)
		if o.failedTurn > 0 && o.turns > o.failedTurn {
			o.recovery.Turns++
			o.recovery.Tokens += usage.Total
		}
	case harness.ToolStart:
		o.calls++
		metric := o.tools[event.Name]
		if metric == nil {
			metric = &ToolMetric{Name: event.Name}
			o.tools[event.Name] = metric
			o.order = append(o.order, event.Name)
		}
		metric.Calls++
	case harness.ToolEnd:
		o.toolTime += event.Duration
		metric := o.tools[event.Name]
		if metric == nil {
			metric = &ToolMetric{Name: event.Name}
			o.tools[event.Name] = metric
			o.order = append(o.order, event.Name)
		}
		metric.DurationMs += event.Duration
		if event.IsError || failedCommand(event.Name, event.Output) {
			o.failures++
			metric.Failures++
			if o.firstFailAt.IsZero() {
				o.firstFailAt = time.Now()
				o.failedTurn = o.turns + 1
			}
		}
	case harness.LLMRetry:
		o.retries++
	case harness.CompactEnd:
		o.compactions++
	case harness.FinalResponse:
		o.final = event.Text
	case harness.AgentEnd:
		o.runErr = event.Error
		if !o.firstFailAt.IsZero() {
			o.recovery.DurationMs = time.Since(o.firstFailAt).Milliseconds()
		}
	}
}

func (o *observer) apply(result *TestResult) {
	result.Turns = o.turns
	result.ToolCalls = o.calls
	result.ToolFailures = o.failures
	result.ToolDurationMs = o.toolTime
	result.LLMRetries = o.retries
	result.Compactions = o.compactions
	result.Recovery = o.recovery
	result.FinalResponse = o.final
	for _, name := range o.order {
		result.Tools = append(result.Tools, *o.tools[name])
	}
}

func failedCommand(name, output string) bool {
	return name == "bash" && (strings.Contains(output, "[exit code ") ||
		strings.Contains(output, "[command timed out"))
}

func newUsage(usage llm.Usage) Usage {
	out := Usage{
		Input: usage.Input, Output: usage.Output, CacheRead: usage.CacheRead,
		CacheWrite: usage.CacheWrite, Reasoning: usage.Reasoning,
		Total: usage.Input + usage.Output + usage.CacheRead + usage.CacheWrite,
	}
	out.CacheHitRate = cacheHitRate(out.CacheRead, out.CacheWrite)
	out.CacheServedRatio = cacheServedRatio(out.Input, out.CacheRead)
	return out
}

func addUsage(total, value Usage) Usage {
	total.Input += value.Input
	total.Output += value.Output
	total.CacheRead += value.CacheRead
	total.CacheWrite += value.CacheWrite
	total.Reasoning += value.Reasoning
	total.Total += value.Total
	total.CacheHitRate = cacheHitRate(total.CacheRead, total.CacheWrite)
	total.CacheServedRatio = cacheServedRatio(total.Input, total.CacheRead)
	return total
}

func cacheHitRate(cacheRead, cacheWrite int) float64 {
	if cacheRead+cacheWrite <= 0 {
		return 0
	}
	return float64(cacheRead) / float64(cacheRead+cacheWrite)
}

func cacheServedRatio(input, cacheRead int) float64 {
	if input+cacheRead <= 0 {
		return 0
	}
	return float64(cacheRead) / float64(input+cacheRead)
}
