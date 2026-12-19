package eval

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boy-hack/tiny-go-harness/harness/dag"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

// SWEDAGInstance is a SWEInstance plus the original dataset row. The raw row is
// required by the official grader, which rebuilds the exact TestSpec from
// FAIL_TO_PASS, PASS_TO_PASS, test_patch, version, and environment_setup_commit.
type SWEDAGInstance struct {
	SWEInstance
	Raw json.RawMessage
}

// SWEDAGOptions controls a DAG-mode SWE-bench run with official grading.
type SWEDAGOptions struct {
	Model        string
	BaseURL      string
	APIKey       string
	DatasetURL   string
	CacheDir     string
	Data         string
	Instance     string
	Limit        int
	WorkRoot     string
	MaxTurns     int
	Timeout      time.Duration
	GradeTimeout time.Duration
	Feedback     string
	Output       string
	Predictions  string
	PythonBin    string
	Grader       string
	TracePath    string
	KeepWorkDir  bool
}

// SWEDAGHooks lets callers inject console progress reporting for a DAG run.
type SWEDAGHooks struct {
	OnBegin  func(model string, count int)
	OnStart  func(SWEDAGInstance)
	OnResult func(SWEDAGResult)
}

// SWEDAGResult extends SWEResult with the official resolved verdict.
type SWEDAGResult struct {
	SWEResult
	Resolved         bool   `json:"resolved"`
	FinalResponse    string `json:"final_response,omitempty"`
	ValidationOutput string `json:"validation_output,omitempty"`
	GraphSummary     string `json:"graph_summary,omitempty"`
}

// SWEDAGReport aggregates a DAG SWE-bench run with official grading counts.
type SWEDAGReport struct {
	Model        string         `json:"model"`
	StartedAt    time.Time      `json:"started_at"`
	DurationMs   int64          `json:"duration_ms"`
	Total        int            `json:"total"`
	Resolved     int            `json:"resolved"`
	Generated    int            `json:"generated"`
	Failed       int            `json:"failed"`
	Usage        Usage          `json:"usage"`
	Turns        int            `json:"turns"`
	ToolCalls    int            `json:"tool_calls"`
	ToolFailures int            `json:"tool_failures"`
	Results      []SWEDAGResult `json:"results"`
}

// LoadSWEDAGInstances reads a JSON array or JSONL file while preserving each
// row's raw bytes for the official grader.
func LoadSWEDAGInstances(path string) ([]SWEDAGInstance, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open SWE-bench dataset: %w", err)
	}
	defer file.Close()
	return decodeSWEDAGInstances(file)
}

func decodeSWEDAGInstances(reader io.Reader) ([]SWEDAGInstance, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read SWE-bench dataset: %w", err)
	}
	var array []json.RawMessage
	if json.Unmarshal(data, &array) == nil {
		return decodeSWEDAGRows(array)
	}
	var rows []json.RawMessage
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) != "" {
			rows = append(rows, append(json.RawMessage(nil), scanner.Bytes()...))
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read SWE-bench JSONL: %w", err)
	}
	return decodeSWEDAGRows(rows)
}

func decodeSWEDAGRows(rows []json.RawMessage) ([]SWEDAGInstance, error) {
	instances := make([]SWEDAGInstance, 0, len(rows))
	seen := make(map[string]bool)
	for index, row := range rows {
		var instance SWEInstance
		if err := json.Unmarshal(row, &instance); err != nil {
			return nil, fmt.Errorf("decode SWE-bench row %d: %w", index+1, err)
		}
		if instance.InstanceID == "" || instance.Repo == "" || instance.BaseCommit == "" || strings.TrimSpace(instance.ProblemStatement) == "" {
			return nil, fmt.Errorf("SWE-bench row %d lacks instance_id, repo, base_commit, or problem_statement", index+1)
		}
		if seen[instance.InstanceID] {
			return nil, fmt.Errorf("duplicate SWE-bench instance_id %q", instance.InstanceID)
		}
		seen[instance.InstanceID] = true
		instances = append(instances, SWEDAGInstance{
			SWEInstance: instance,
			Raw:         append(json.RawMessage(nil), row...),
		})
	}
	return instances, nil
}

// SelectSWEDAGInstances filters by ID before applying the optional limit.
func SelectSWEDAGInstances(instances []SWEDAGInstance, id string, limit int) ([]SWEDAGInstance, error) {
	if id != "" {
		for _, instance := range instances {
			if instance.InstanceID == id {
				return []SWEDAGInstance{instance}, nil
			}
		}
		return nil, fmt.Errorf("SWE-bench instance %q not found", id)
	}
	if limit < 0 {
		return nil, errors.New("SWE-bench limit cannot be negative")
	}
	if limit > 0 && len(instances) > limit {
		instances = instances[:limit]
	}
	return instances, nil
}

// RunSwebenchDAG runs selected instances through the DAG scheduler and grades
// each prove_end claim with the official Docker harness. It returns the report
// along with the metrics and predictions paths.
func RunSwebenchDAG(ctx context.Context, opts SWEDAGOptions, hooks SWEDAGHooks) (SWEDAGReport, string, string, error) {
	model, baseURL, apiKey := ResolveEndpoint(opts.Model, opts.BaseURL, opts.APIKey)
	dataPath := opts.Data
	if dataPath == "" {
		path, err := FetchSWEDataset(ctx, nil, opts.DatasetURL, opts.CacheDir)
		if err != nil {
			return SWEDAGReport{}, "", "", err
		}
		dataPath = path
	}
	instances, err := LoadSWEDAGInstances(dataPath)
	if err != nil {
		return SWEDAGReport{}, "", "", err
	}
	instances, err = SelectSWEDAGInstances(instances, opts.Instance, opts.Limit)
	if err != nil {
		return SWEDAGReport{}, "", "", err
	}
	runID := time.Now().Format("20060102-150405")
	workRoot := opts.WorkRoot
	if workRoot == "" {
		workRoot = filepath.Join("benchmark-workspaces", "swebench-dag", runID)
	}
	output := opts.Output
	if output == "" {
		output = filepath.Join("benchmark-results", "swebench-dag-"+runID+".json")
	}
	predictions := opts.Predictions
	if predictions == "" {
		predictions = output[:len(output)-len(filepath.Ext(output))] + ".predictions.jsonl"
	}
	if hooks.OnBegin != nil {
		hooks.OnBegin(model, len(instances))
	}
	runner := SWEDAGRunner{
		Model: model,
		NewProvider: func() llm.Provider {
			return newProvider(baseURL, apiKey, model)
		},
		Options:  opts,
		OnStart:  hooks.OnStart,
		OnResult: hooks.OnResult,
	}
	runner.Options.WorkRoot = workRoot
	report, err := runner.Generate(ctx, instances, predictions)
	if err != nil {
		return report, output, predictions, err
	}
	if err := WriteSWEDAGReport(output, report); err != nil {
		return report, output, predictions, err
	}
	return report, output, predictions, nil
}

// WriteSWEDAGReport saves DAG metrics including official resolved verdicts.
func WriteSWEDAGReport(path string, report SWEDAGReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode SWE-bench DAG metrics: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write SWE-bench DAG metrics: %w", err)
	}
	return nil
}

// SWEDAGRunner generates predictions through the DAG scheduler and grades each
// prove_end claim with the official Docker harness.
type SWEDAGRunner struct {
	Model       string
	NewProvider func() llm.Provider
	Options     SWEDAGOptions
	OnStart     func(SWEDAGInstance)
	OnResult    func(SWEDAGResult)
}

// Generate runs instances serially and exports predictions and partial reports
// after every case.
func (r SWEDAGRunner) Generate(ctx context.Context, instances []SWEDAGInstance, predictionsPath string) (SWEDAGReport, error) {
	started := time.Now()
	report := SWEDAGReport{Model: r.Model, StartedAt: started, Total: len(instances)}
	predictions := make([]SWEPrediction, 0, len(instances))
	for _, instance := range instances {
		if r.OnStart != nil {
			r.OnStart(instance)
		}
		result, prediction := r.generateOne(ctx, instance)
		if r.OnResult != nil {
			r.OnResult(result)
		}
		report.Results = append(report.Results, result)
		report.Usage = addUsage(report.Usage, result.Usage)
		report.Turns += result.Turns
		report.ToolCalls += result.ToolCalls
		report.ToolFailures += result.ToolFailures
		if result.Resolved {
			report.Resolved++
		}
		if result.Generated {
			report.Generated++
		} else {
			report.Failed++
		}
		predictions = append(predictions, prediction)
		if err := WriteSWEPredictions(predictionsPath, predictions); err != nil {
			return report, err
		}
		partial := strings.TrimSuffix(predictionsPath, ".predictions.jsonl") + ".partial.json"
		if partial == predictionsPath {
			partial = predictionsPath + ".partial.json"
		}
		report.DurationMs = time.Since(started).Milliseconds()
		if err := WriteSWEDAGReport(partial, report); err != nil {
			return report, err
		}
	}
	report.DurationMs = time.Since(started).Milliseconds()
	return report, nil
}

func (r SWEDAGRunner) generateOne(parent context.Context, instance SWEDAGInstance) (result SWEDAGResult, prediction SWEPrediction) {
	started := time.Now()
	result = SWEDAGResult{SWEResult: SWEResult{InstanceID: instance.InstanceID, Repo: instance.Repo, BaseCommit: instance.BaseCommit, Stage: "setup"}}
	prediction = SWEPrediction{InstanceID: instance.InstanceID, ModelNameOrPath: r.Model}
	defer func() { result.DurationMs = time.Since(started).Milliseconds() }()
	if instance.InstanceID == "" || instance.Repo == "" || instance.BaseCommit == "" || strings.TrimSpace(instance.ProblemStatement) == "" {
		result.Error = "invalid SWE-bench instance"
		return result, prediction
	}
	if r.NewProvider == nil {
		result.Error = "benchmark provider factory is required"
		return result, prediction
	}
	options := r.Options
	root := options.WorkRoot
	if root == "" {
		root = filepath.Join("benchmark-workspaces", "swebench-dag")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		result.Error = err.Error()
		return result, prediction
	}
	workDir := filepath.Join(root, instance.InstanceID)
	result.WorkDir = workDir
	if info, err := os.Stat(workDir); err == nil && info.IsDir() {
		result.Error = "workspace already exists; choose a new work root or remove the old run explicitly"
		return result, prediction
	}
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	setupStarted := time.Now()
	if err := (gitSWEExecutor{}).Prepare(ctx, instance.SWEInstance, workDir); err != nil {
		result.Error = err.Error()
		return result, prediction
	}
	result.SetupDurationMs = time.Since(setupStarted).Milliseconds()
	model := r.NewProvider()
	if model == nil {
		result.Error = "benchmark provider factory returned nil"
		return result, prediction
	}
	judge := &sweDAGJudge{instance: instance, workDir: workDir, opts: options}
	roleTurns := dag.RoleTurns{}
	if options.MaxTurns > 0 {
		roleTurns = dag.RoleTurns{Bootstrap: options.MaxTurns, Execute: options.MaxTurns, Decide: options.MaxTurns}
	}
	runner, err := dag.NewRunner(dag.Config{
		Provider:          model,
		Tools:             tools.NewRegistry(tools.Local(workDir)...),
		WorkDir:           workDir,
		Goal:              swePrompt(instance.SWEInstance, options.Feedback),
		ExpectedResult:    "The official SWE-bench harness reports every FAIL_TO_PASS test passing and every PASS_TO_PASS test still passing after the patch is applied.",
		Judge:             judge,
		RoleTurns:         roleTurns,
		TracePath:         options.TracePath,
		ExtraInstructions: "Solve the supplied repository issue. Do not inspect git remotes, later commits, pull requests, or online solutions. Do not modify tests unless the issue explicitly requires it. Do not commit or revert changes. Leave the working tree with the source patch, call report_finding with reproducible evidence, then request_review. prove_end runs only in the review beat and takes a reason.",
	})
	if err != nil {
		result.Error = err.Error()
		return result, prediction
	}
	result.Stage = "agent"
	observer := newObserver()
	agentStarted := time.Now()
	var final string
	var runEnd dag.RunEnd
	for event := range runner.Run(ctx) {
		switch event := event.(type) {
		case dag.AgentEvent:
			observer.observe(event.Event)
		case dag.PhaseEnded:
			if event.Final != "" {
				final = event.Final
			}
		case dag.RunEnd:
			runEnd = event
		}
	}
	result.AgentDurationMs = time.Since(agentStarted).Milliseconds()
	applySWEMetrics(&result.SWEResult, observer, runner.Stats())
	result.FinalResponse = final
	result.ValidationOutput = judge.output()
	if runEnd.Success {
		result.Resolved = true
		result.Stage = "resolved"
	} else if runEnd.Error != nil {
		result.Error = runEnd.Error.Error()
	} else if ctx.Err() != nil {
		result.Error = ctx.Err().Error()
	}
	if runEnd.Summary != "" {
		result.GraphSummary = runEnd.Summary
	}
	result.Stage = "patch"
	patchStarted := time.Now()
	patch, err := (gitSWEExecutor{}).Patch(context.Background(), workDir)
	result.PatchDurationMs = time.Since(patchStarted).Milliseconds()
	if err != nil {
		if result.Error == "" {
			result.Error = err.Error()
		}
		return result, prediction
	}
	prediction.ModelPatch = patch
	result.PatchBytes = len(patch)
	result.Generated = true
	if !result.Resolved && result.Error == "" {
		result.Stage = "generated"
	}
	return result, prediction
}

// sweDAGJudge grades a prove_end claim with the official SWE-bench Docker
// harness. Grade failures never error the run; they only reject the claim.
type sweDAGJudge struct {
	instance SWEDAGInstance
	workDir  string
	opts     SWEDAGOptions
	mu       sync.Mutex
	last     string
}

func (j *sweDAGJudge) Prove(ctx context.Context, in dag.ProveContext) (bool, string, error) {
	patch, err := (gitSWEExecutor{}).Patch(ctx, j.workDir)
	if err != nil {
		j.setLast("collect patch: " + err.Error())
		return false, j.output(), nil
	}
	if strings.TrimSpace(patch) == "" {
		j.setLast("working tree has no changes yet")
		return false, j.output(), nil
	}
	instanceFile, err := os.CreateTemp("", "dag-swe-instance-*.json")
	if err != nil {
		j.setLast("create instance file: " + err.Error())
		return false, j.output(), nil
	}
	defer os.Remove(instanceFile.Name())
	if _, err := instanceFile.Write(j.instance.Raw); err != nil {
		instanceFile.Close()
		j.setLast("write instance file: " + err.Error())
		return false, j.output(), nil
	}
	if err := instanceFile.Close(); err != nil {
		j.setLast("close instance file: " + err.Error())
		return false, j.output(), nil
	}
	patchFile, err := os.CreateTemp("", "dag-swe-patch-*.diff")
	if err != nil {
		j.setLast("create patch file: " + err.Error())
		return false, j.output(), nil
	}
	defer os.Remove(patchFile.Name())
	if _, err := patchFile.WriteString(patch); err != nil {
		patchFile.Close()
		j.setLast("write patch file: " + err.Error())
		return false, j.output(), nil
	}
	if err := patchFile.Close(); err != nil {
		j.setLast("close patch file: " + err.Error())
		return false, j.output(), nil
	}
	resultFile, err := os.CreateTemp("", "dag-swe-result-*.json")
	if err != nil {
		j.setLast("create result file: " + err.Error())
		return false, j.output(), nil
	}
	resultPath := resultFile.Name()
	resultFile.Close()
	defer os.Remove(resultPath)

	gradeTimeout := j.opts.GradeTimeout
	if gradeTimeout <= 0 {
		gradeTimeout = 30 * time.Minute
	}
	runID := "dag-swe-" + j.instance.InstanceID + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	command := exec.CommandContext(ctx, j.pythonBin(), "-X", "utf8", j.grader(),
		"--instance", instanceFile.Name(),
		"--patch", patchFile.Name(),
		"--run-id", runID,
		"--timeout", strconv.Itoa(int(gradeTimeout/time.Second)),
		"--result", resultPath,
	)
	command.Env = append(os.Environ(), "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
	var out strings.Builder
	command.Stdout = &out
	command.Stderr = &out
	if err := command.Run(); err != nil {
		j.setLast(safeTail(out.String()))
		if ctx.Err() != nil {
			j.setLast("grading aborted: " + ctx.Err().Error() + "\n" + safeTail(out.String()))
		}
		return false, j.output(), nil
	}
	data, err := os.ReadFile(resultPath)
	if err != nil {
		j.setLast("read grader result: " + err.Error())
		return false, j.output(), nil
	}
	var graded struct {
		Resolved   bool   `json:"resolved"`
		Completed  bool   `json:"completed"`
		TestOutput string `json:"test_output"`
	}
	if err := json.Unmarshal(data, &graded); err != nil {
		j.setLast("decode grader result: " + err.Error())
		return false, j.output(), nil
	}
	j.setLast(graded.TestOutput)
	return graded.Resolved, j.output(), nil
}

func (j *sweDAGJudge) pythonBin() string {
	if strings.TrimSpace(j.opts.PythonBin) != "" {
		return j.opts.PythonBin
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(".venv-swebench", "Scripts", "python.exe")
	}
	return filepath.Join(".venv-swebench", "bin", "python")
}

func (j *sweDAGJudge) grader() string {
	if strings.TrimSpace(j.opts.Grader) != "" {
		return j.opts.Grader
	}
	return filepath.Join("cmd", "swebench", "grade_one.py")
}

func (j *sweDAGJudge) setLast(text string) {
	j.mu.Lock()
	j.last = safeTail(text)
	j.mu.Unlock()
}

func (j *sweDAGJudge) output() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.last
}

func safeTail(text string) string {
	const maxTail = 12000
	text = strings.TrimSpace(text)
	if len(text) <= maxTail {
		return text
	}
	return text[len(text)-maxTail:]
}
