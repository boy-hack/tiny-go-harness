package eval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/harness/dag"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

// DAGSuite returns SWE-style tasks solved through the DAG run mode. Success is
// determined by the test command: the worker must report a finding and call
// prove_end, which the runner gates on go test.
func DAGSuite() []TestCase {
	return []TestCase{
		{
			ID:   "dag_fix_product",
			Name: "修复 Multiply 的实现",
			Files: []File{
				{Path: "go.mod", Content: "module bench/calc\n\ngo 1.26.0\n"},
				{Path: "calc.go", Content: `package calc

func Multiply(a, b int) int {
	return a + b
}
`},
				{Path: "calc_test.go", Content: `package calc

import "testing"

func TestMultiply(t *testing.T) {
	if got := Multiply(6, 7); got != 42 {
		t.Fatalf("Multiply(6, 7) = %d, want 42", got)
	}
	if got := Multiply(-2, 3); got != -6 {
		t.Fatalf("Multiply(-2, 3) = %d, want -6", got)
	}
}
`},
			},
			TaskPrompt:      "Issue: Multiply returns a + b instead of a * b. Fix the implementation in calc.go so the tests pass.",
			ValidateCommand: []string{"go", "test", "./..."},
			MaxTurns:        40,
		},
		{
			ID:   "dag_reverse_string",
			Name: "实现 Reverse 函数",
			Files: []File{
				{Path: "go.mod", Content: "module bench/text\n\ngo 1.26.0\n"},
				{Path: "text.go", Content: `package text

func Reverse(s string) string {
	return ""
}
`},
				{Path: "text_test.go", Content: `package text

import "testing"

func TestReverse(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"hello", "olleh"},
		{"", ""},
		{"a", "a"},
		{"世界", "界世"},
	}
	for _, c := range cases {
		if got := Reverse(c.in); got != c.want {
			t.Fatalf("Reverse(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
`},
			},
			TaskPrompt:      "Issue: Reverse returns an empty string. Implement Reverse in text.go, including Unicode handling, so the tests pass.",
			ValidateCommand: []string{"go", "test", "./..."},
			MaxTurns:        40,
		},
		{
			ID:   "dag_parse_config",
			Name: "修复配置版本号解析",
			Files: []File{
				{Path: "go.mod", Content: "module bench/config\n\ngo 1.26.0\n"},
				{Path: "config.json", Content: "{\"name\":\"tiny-go-harness\",\"version\":\"v2.0.0\"}\n"},
				{Path: "config.go", Content: `package config

import (
	"encoding/json"
	"os"
)

type Config struct {
	Name    string ` + "`json:\"name\"`" + `
	Version string ` + "`json:\"ver\"`" + `
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}
`},
				{Path: "config_test.go", Content: `package config

import "testing"

func TestLoadVersion(t *testing.T) {
	cfg, err := Load("config.json")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Version != "v2.0.0" {
		t.Fatalf("Version = %q, want v2.0.0", cfg.Version)
	}
}
`},
			},
			TaskPrompt:      "Issue: Load returns an empty Version because the JSON struct tag uses \"ver\" but the file has \"version\". Fix the tag in config.go so the tests pass.",
			ValidateCommand: []string{"go", "test", "./..."},
			MaxTurns:        40,
		},
	}
}

// DAGOptions controls a DAG-mode benchmark run.
type DAGOptions struct {
	Model   string
	BaseURL string
	APIKey  string
	Output  string
	Keep    bool
	// Limit is the maximum number of cases. 0 runs the full suite.
	Limit int
}

// DAGHooks lets callers inject console progress reporting.
type DAGHooks struct {
	OnBegin  func(model string, count int)
	OnStart  func(TestCase)
	OnResult func(TestResult)
}

// RunDAG executes the DAG suite serially. Success requires prove_end to pass
// the test command, so a case passes only when the worker actually finished the
// task and the judge verified it.
func RunDAG(ctx context.Context, opts DAGOptions, hooks DAGHooks) (SuiteReport, string, error) {
	model, baseURL, apiKey := ResolveEndpoint(opts.Model, opts.BaseURL, opts.APIKey)
	cases := DAGSuite()
	if opts.Limit > 0 && opts.Limit < len(cases) {
		cases = cases[:opts.Limit]
	}
	if hooks.OnBegin != nil {
		hooks.OnBegin(model, len(cases))
	}
	runner := Runner{
		Model: model,
		NewProvider: func() llm.Provider {
			return newProvider(baseURL, apiKey, model)
		},
		WorkRoot:    "benchmark-workspaces",
		KeepWorkDir: opts.Keep,
		OnStart:     hooks.OnStart,
		OnResult:    hooks.OnResult,
	}
	report := runner.RunDAGSuite(ctx, cases)
	path := opts.Output
	if path == "" {
		path = filepath.Join("benchmark-results", "dag-"+time.Now().Format("20060102-150405")+".json")
	}
	if err := WriteReport(path, report); err != nil {
		return report, path, err
	}
	return report, path, nil
}

// RunDAGSuite executes DAG cases serially with isolated workspaces.
func (r Runner) RunDAGSuite(ctx context.Context, cases []TestCase) SuiteReport {
	started := time.Now()
	report := SuiteReport{Model: r.Model, StartedAt: started, Total: len(cases)}
	for _, testCase := range cases {
		if r.OnStart != nil {
			r.OnStart(testCase)
		}
		result := r.runDAGTest(ctx, testCase)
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

// DAGExecution is one DAG benchmark attempt, including the graph the runner left behind.
type DAGExecution struct {
	Result  TestResult
	End     dag.RunEnd
	Nodes   []dag.Node
	Edges   []dag.Edge
	Judge   string
	Outside bool
}

// ExecuteDAG runs one case. texts replaces role prompts when a field is set.
func (r Runner) ExecuteDAG(parent context.Context, testCase TestCase, texts dag.RoleTexts) (out DAGExecution) {
	started := time.Now()
	out.Result = TestResult{TestCaseID: testCase.ID, Name: testCase.Name, Stage: "setup"}
	defer func() { out.Result.DurationMs = time.Since(started).Milliseconds() }()
	result := &out.Result
	if err := validateCase(testCase); err != nil {
		result.Error = err.Error()
		return out
	}
	workDir, err := r.createWorkDir(testCase.ID)
	if err != nil {
		result.Error = err.Error()
		return out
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
		return out
	}
	if r.NewProvider == nil {
		result.Error = "benchmark provider factory is required"
		return out
	}
	model := r.NewProvider()
	if model == nil {
		result.Error = "benchmark provider factory returned nil"
		return out
	}

	judge := newCommandJudge(testCase)
	runner, err := dag.NewRunner(dag.Config{
		Provider:       model,
		Tools:          tools.NewRegistry(tools.Local(workDir)...),
		WorkDir:        workDir,
		Goal:           testCase.TaskPrompt,
		ExpectedResult: "验收命令通过",
		Judge:          judge,
		GenerateHTML:   true,
		RoleTexts:      texts,
	})
	if err != nil {
		result.Error = err.Error()
		return out
	}

	timeout := testCase.Timeout
	if timeout <= 0 {
		timeout = time.Hour
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	observer := newObserver()
	agentStarted := time.Now()
	var runEnd dag.RunEnd
	var final string
	for event := range runner.Run(ctx) {
		switch event := event.(type) {
		case dag.AgentEvent:
			observer.observe(event.Event)
			if start, ok := event.Event.(harness.ToolStart); ok && toolOutside(workDir, start.Args) {
				out.Outside = true
			}
		case dag.PhaseEnded:
			if event.Final != "" {
				final = event.Final
			}
		case dag.RunEnd:
			runEnd = event
		}
	}
	out.End = runEnd
	out.Nodes, out.Edges = runner.Store().Snapshot()
	out.Judge = judge.output()
	result.AgentDurationMs = time.Since(agentStarted).Milliseconds()
	observer.apply(result)
	result.Usage = newUsage(runner.Stats())
	result.FinalResponse = final
	result.ValidationOutput = judge.output()

	if runEnd.Success {
		result.Passed = true
		result.Stage = "passed"
		return out
	}
	result.Stage = "agent"
	if runEnd.Error != nil {
		result.Error = runEnd.Error.Error()
	} else if ctx.Err() != nil {
		result.Error = ctx.Err().Error()
	} else {
		result.Error = "DAG 未证明目标（prove_end 未被验收通过）"
	}
	return out
}

func (r Runner) runDAGTest(parent context.Context, testCase TestCase) TestResult {
	return r.ExecuteDAG(parent, testCase, dag.RoleTexts{}).Result
}

func toolOutside(workDir, args string) bool {
	root := strings.ToLower(filepath.Clean(workDir))
	for _, field := range strings.Fields(args) {
		field = strings.Trim(field, `"'`)
		if field == "" {
			continue
		}
		slash := strings.HasPrefix(field, "/") || strings.HasPrefix(field, `\`)
		if !slash && !filepath.IsAbs(field) {
			continue
		}
		clean := strings.ToLower(filepath.Clean(field))
		if !strings.HasPrefix(clean, root) {
			return true
		}
	}
	return false
}

// commandJudge adapts a TestCase's validation command into a dag.Judge. It
// captures the last validation output for the result report.
type commandJudge struct {
	testCase TestCase
	mu       sync.Mutex
	last     string
}

func newCommandJudge(testCase TestCase) *commandJudge {
	return &commandJudge{testCase: testCase}
}

func (j *commandJudge) Prove(ctx context.Context, in dag.ProveContext) (bool, string, error) {
	output, err := runValidation(ctx, in.WorkDir, j.testCase)
	j.mu.Lock()
	j.last = output
	j.mu.Unlock()
	if err != nil {
		return false, output, nil
	}
	return true, output, nil
}

func (j *commandJudge) output() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.last
}
