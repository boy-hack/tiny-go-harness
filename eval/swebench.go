package eval

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

const DefaultSWEDatasetURL = "https://datasets-server.huggingface.co/rows?dataset=princeton-nlp%2FSWE-bench_Lite&config=default&split=test&offset=0&length=100"

// SWEInstance contains only the public inputs needed to solve a SWE-bench task.
type SWEInstance struct {
	InstanceID       string `json:"instance_id"`
	Repo             string `json:"repo"`
	BaseCommit       string `json:"base_commit"`
	ProblemStatement string `json:"problem_statement"`
	HintsText        string `json:"hints_text,omitempty"`
	Version          string `json:"version,omitempty"`
}

// SWEOptions controls dataset selection and patch generation.
type SWEOptions struct {
	DatasetURL string
	CacheDir   string
	InstanceID string
	Limit      int
	WorkRoot   string
	MaxTurns   int
	Timeout    time.Duration
	Feedback   string
	HTTPClient *http.Client
	Executor   SWEExecutor
}

// SWEExecutor prepares the base revision and returns the final git diff.
type SWEExecutor interface {
	Prepare(ctx context.Context, instance SWEInstance, workDir string) error
	Patch(ctx context.Context, workDir string) (string, error)
}

// SWERunner generates official-format predictions and detailed local metrics.
type SWERunner struct {
	Model       string
	NewProvider func() llm.Provider
	Options     SWEOptions
	OnStart     func(SWEInstance)
	OnResult    func(SWEResult)
}

// SWEResult describes patch generation, not an official resolved verdict.
type SWEResult struct {
	InstanceID      string          `json:"instance_id"`
	Repo            string          `json:"repo"`
	BaseCommit      string          `json:"base_commit"`
	Generated       bool            `json:"generated"`
	Stage           string          `json:"stage"`
	Error           string          `json:"error,omitempty"`
	WorkDir         string          `json:"work_dir,omitempty"`
	DurationMs      int64           `json:"duration_ms"`
	SetupDurationMs int64           `json:"setup_duration_ms"`
	AgentDurationMs int64           `json:"agent_duration_ms"`
	PatchDurationMs int64           `json:"patch_duration_ms"`
	PatchBytes      int             `json:"patch_bytes"`
	Turns           int             `json:"turns"`
	Usage           Usage           `json:"usage"`
	ToolCalls       int             `json:"tool_calls"`
	ToolFailures    int             `json:"tool_failures"`
	ToolDurationMs  int64           `json:"tool_duration_ms"`
	Tools           []ToolMetric    `json:"tools"`
	LLMRetries      int             `json:"llm_retries"`
	Compactions     int             `json:"compactions"`
	Recovery        RecoveryMetrics `json:"recovery"`
}

// SWEReport aggregates resource use without implying official benchmark scores.
type SWEReport struct {
	Model        string      `json:"model"`
	StartedAt    time.Time   `json:"started_at"`
	DurationMs   int64       `json:"duration_ms"`
	Total        int         `json:"total"`
	Generated    int         `json:"generated"`
	Failed       int         `json:"failed"`
	Usage        Usage       `json:"usage"`
	Turns        int         `json:"turns"`
	ToolCalls    int         `json:"tool_calls"`
	ToolFailures int         `json:"tool_failures"`
	Results      []SWEResult `json:"results"`
}

// SWEPrediction is the official JSONL prediction schema.
type SWEPrediction struct {
	InstanceID      string `json:"instance_id"`
	ModelNameOrPath string `json:"model_name_or_path"`
	ModelPatch      string `json:"model_patch"`
}

type gitSWEExecutor struct{}

func (gitSWEExecutor) Prepare(ctx context.Context, instance SWEInstance, workDir string) error {
	if err := runGit(ctx, "", "clone", "--no-checkout", "--filter=blob:none", "https://github.com/"+instance.Repo+".git", workDir); err != nil {
		return fmt.Errorf("clone %s: %w", instance.Repo, err)
	}
	if err := runGit(ctx, workDir, "checkout", "--detach", instance.BaseCommit); err != nil {
		return fmt.Errorf("checkout %s: %w", instance.BaseCommit, err)
	}
	return nil
}

func (gitSWEExecutor) Patch(ctx context.Context, workDir string) (string, error) {
	if err := runGit(ctx, workDir, "add", "-N", "."); err != nil {
		return "", fmt.Errorf("stage new files for diff: %w", err)
	}
	var output strings.Builder
	if err := runGitOutput(ctx, workDir, &output, "diff", "--no-ext-diff", "--binary"); err != nil {
		return "", fmt.Errorf("generate git diff: %w", err)
	}
	return output.String(), nil
}

// LoadSWEInstances reads official-style JSONL or a JSON array.
func LoadSWEInstances(path string) ([]SWEInstance, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open SWE-bench dataset: %w", err)
	}
	defer file.Close()
	return decodeSWEInstances(file)
}

func decodeSWEInstances(reader io.Reader) ([]SWEInstance, error) {
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("read SWE-bench dataset: %w", err)
	}
	var array []json.RawMessage
	if json.Unmarshal(data, &array) == nil {
		return decodeSWERows(array)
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
	return decodeSWERows(rows)
}

func decodeSWERows(rows []json.RawMessage) ([]SWEInstance, error) {
	instances := make([]SWEInstance, 0, len(rows))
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
		instances = append(instances, instance)
	}
	return instances, nil
}

// FetchSWEDataset retrieves a JSON/JSONL export and caches it locally.
func FetchSWEDataset(ctx context.Context, client *http.Client, url, cacheDir string) (string, error) {
	if url == "" {
		url = DefaultSWEDatasetURL
	}
	if cacheDir == "" {
		cacheDir = "benchmark-data"
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("create dataset cache: %w", err)
	}
	path := filepath.Join(cacheDir, "swe-bench-"+strconv.FormatUint(stableTextHash(url), 16)+".json")
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Minute}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("create dataset request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("download SWE-bench dataset: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("download SWE-bench dataset: HTTP %s", response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 128<<20))
	if err != nil {
		return "", fmt.Errorf("read SWE-bench response: %w", err)
	}
	var payload struct {
		Rows []struct {
			Row json.RawMessage `json:"row"`
		} `json:"rows"`
	}
	if json.Unmarshal(data, &payload) == nil && len(payload.Rows) > 0 {
		rows := make([]json.RawMessage, 0, len(payload.Rows))
		for _, item := range payload.Rows {
			rows = append(rows, item.Row)
		}
		data, err = json.Marshal(rows)
		if err != nil {
			return "", fmt.Errorf("encode SWE-bench cache: %w", err)
		}
	}
	if _, err := decodeSWEInstances(strings.NewReader(string(data))); err != nil {
		return "", fmt.Errorf("downloaded data is not SWE-bench JSON/JSONL: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("cache SWE-bench dataset: %w", err)
	}
	return path, nil
}

// SelectSWEInstances filters by ID before applying the optional limit.
func SelectSWEInstances(instances []SWEInstance, id string, limit int) ([]SWEInstance, error) {
	if id != "" {
		for _, instance := range instances {
			if instance.InstanceID == id {
				return []SWEInstance{instance}, nil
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

// Generate runs tasks serially and exports predictions after every case.
func (r SWERunner) Generate(ctx context.Context, instances []SWEInstance, predictionsPath string) (SWEReport, error) {
	started := time.Now()
	report := SWEReport{Model: r.Model, StartedAt: started, Total: len(instances)}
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
		if result.Generated {
			report.Generated++
		} else {
			report.Failed++
		}
		predictions = append(predictions, prediction)
		if err := WriteSWEPredictions(predictionsPath, predictions); err != nil {
			return report, err
		}
		metricsPath := strings.TrimSuffix(predictionsPath, ".predictions.jsonl") + ".partial.json"
		if metricsPath == predictionsPath {
			metricsPath = predictionsPath + ".partial.json"
		}
		{
			report.DurationMs = time.Since(started).Milliseconds()
			if err := WriteSWEReport(metricsPath, report); err != nil {
				return report, err
			}
		}
	}
	report.DurationMs = time.Since(started).Milliseconds()
	return report, nil
}

// WriteSWEReport saves generation metrics; it is not an official resolved report.
func WriteSWEReport(path string, report SWEReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode SWE-bench metrics: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write SWE-bench metrics: %w", err)
	}
	return nil
}

// WriteSWEPredictions writes the JSONL accepted by the official evaluator.
func WriteSWEPredictions(path string, predictions []SWEPrediction) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create predictions directory: %w", err)
	}
	var content strings.Builder
	for _, prediction := range predictions {
		data, err := json.Marshal(prediction)
		if err != nil {
			return fmt.Errorf("encode SWE-bench prediction: %w", err)
		}
		content.Write(data)
		content.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(content.String()), 0o644); err != nil {
		return fmt.Errorf("write SWE-bench predictions: %w", err)
	}
	return nil
}

func (r SWERunner) generateOne(parent context.Context, instance SWEInstance) (result SWEResult, prediction SWEPrediction) {
	started := time.Now()
	result = SWEResult{InstanceID: instance.InstanceID, Repo: instance.Repo, BaseCommit: instance.BaseCommit, Stage: "setup"}
	prediction = SWEPrediction{InstanceID: instance.InstanceID, ModelNameOrPath: r.Model}
	defer func() { result.DurationMs = time.Since(started).Milliseconds() }()
	if instance.InstanceID == "" || instance.Repo == "" || instance.BaseCommit == "" || instance.ProblemStatement == "" {
		result.Error = "invalid SWE-bench instance"
		return result, prediction
	}
	if r.NewProvider == nil {
		result.Error = "benchmark provider factory is required"
		return result, prediction
	}
	options := r.Options
	executor := options.Executor
	if executor == nil {
		executor = gitSWEExecutor{}
	}
	root := options.WorkRoot
	if root == "" {
		root = "benchmark-workspaces/swebench"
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
	if err := executor.Prepare(ctx, instance, workDir); err != nil {
		result.Error = err.Error()
		return result, prediction
	}
	result.SetupDurationMs = time.Since(setupStarted).Milliseconds()
	maxTurns := options.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 199
	}
	agent, err := harness.New(harness.Config{
		Provider: r.NewProvider(), Tools: tools.NewRegistry(tools.Local(workDir)...),
		WorkDir: workDir, MaxTurns: maxTurns,
		ExtraInstructions: "Solve the supplied repository issue. Do not inspect git remotes, later commits, pull requests, or online solutions. Do not modify tests unless the issue explicitly requires it. Do not commit or revert changes. When finished, leave the working tree with the source patch.",
	}, swePrompt(instance, options.Feedback))
	if err != nil {
		result.Error = err.Error()
		return result, prediction
	}
	defer agent.Close()
	result.Stage = "agent"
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
	applySWEMetrics(&result, observer, usage)
	if observer.runErr != nil || ctx.Err() != nil {
		if observer.runErr != nil {
			result.Error = observer.runErr.Error()
		} else {
			result.Error = ctx.Err().Error()
		}
		return result, prediction
	}
	result.Stage = "patch"
	patchStarted := time.Now()
	patch, err := executor.Patch(context.Background(), workDir)
	result.PatchDurationMs = time.Since(patchStarted).Milliseconds()
	if err != nil {
		result.Error = err.Error()
		return result, prediction
	}
	prediction.ModelPatch = patch
	result.PatchBytes = len(patch)
	result.Generated = true
	result.Stage = "generated"
	return result, prediction
}

func swePrompt(instance SWEInstance, feedback string) string {
	var prompt strings.Builder
	prompt.WriteString("Repository: ")
	prompt.WriteString(instance.Repo)
	prompt.WriteString("\nBase commit: ")
	prompt.WriteString(instance.BaseCommit)
	prompt.WriteString("\n\nIssue:\n")
	prompt.WriteString(instance.ProblemStatement)
	if strings.TrimSpace(instance.HintsText) != "" {
		prompt.WriteString("\n\nHints:\n")
		prompt.WriteString(instance.HintsText)
	}
	if strings.TrimSpace(feedback) != "" {
		prompt.WriteString("\n\nYour previous attempt did not pass. Fix the reported failures below.\n")
		prompt.WriteString(feedback)
	}
	prompt.WriteString("\n\nInvestigate the local source, implement a minimal fix, and stop with a summary. Official tests are applied separately by SWE-bench.")
	return prompt.String()
}

func applySWEMetrics(result *SWEResult, observer *observer, usage llm.Usage) {
	result.Turns = observer.turns
	result.Usage = newUsage(usage)
	result.ToolCalls = observer.calls
	result.ToolFailures = observer.failures
	result.ToolDurationMs = observer.toolTime
	result.LLMRetries = observer.retries
	result.Compactions = observer.compactions
	result.Recovery = observer.recovery
	for _, name := range observer.order {
		result.Tools = append(result.Tools, *observer.tools[name])
	}
}

func runGit(ctx context.Context, dir string, args ...string) error {
	return runGitOutput(ctx, dir, io.Discard, args...)
}

func runGitOutput(ctx context.Context, dir string, output io.Writer, args ...string) error {
	command := exec.CommandContext(ctx, "git", args...)
	command.Dir = dir
	command.Stdout = output
	var stderr strings.Builder
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if len(message) > 4096 {
			message = message[:4096]
		}
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, message)
	}
	return nil
}

func stableTextHash(text string) uint64 {
	const offset = 14695981039346656037
	const prime = 1099511628211
	hash := uint64(offset)
	for _, char := range []byte(text) {
		hash ^= uint64(char)
		hash *= prime
	}
	return hash
}
