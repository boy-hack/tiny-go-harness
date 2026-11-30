package eval

// Benchmark run helpers: shared provider defaults, option structs, and the
// micro / swebench run functions used by the cmd/ entry points.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/llm/provider"
)

const (
	// DefaultBaseURL is the local OpenAI-compatible endpoint used by benchmarks.
	DefaultBaseURL = "http://127.0.0.1:3425/v1"
	// DefaultAPIKey is the local endpoint's static key.
	DefaultAPIKey = "local"
	// DefaultModel is the model resolved when no -model flag is supplied.
	DefaultModel = "group/free"
)

// MicroOptions controls a run of DefaultSuite.
type MicroOptions struct {
	Model   string
	BaseURL string
	APIKey  string
	Output  string
	Keep    bool
}

// SwebenchOptions controls patch generation over a SWE-bench dataset.
type SwebenchOptions struct {
	Model       string
	BaseURL     string
	APIKey      string
	Data        string
	DatasetURL  string
	Instance    string
	Limit       int
	MaxTurns    int
	Timeout     int
	WorkRoot    string
	Output      string
	Predictions string
	Feedback    string
}

// MicroHooks lets callers inject console progress reporting for a micro run.
type MicroHooks struct {
	OnBegin  func(model string, count int)
	OnStart  func(TestCase)
	OnResult func(TestResult)
}

// SWEHooks lets callers inject console progress reporting for a SWE-bench run.
type SWEHooks struct {
	OnBegin  func(model string, count int)
	OnStart  func(SWEInstance)
	OnResult func(SWEResult)
}

func newProvider(baseURL, apiKey, model string) llm.Provider {
	return provider.NewOpenAIProvider(baseURL, apiKey, model)
}

// ResolveEndpoint resolves model, baseURL, and apiKey with precedence:
// explicit argument > environment variables > package defaults.
func ResolveEndpoint(model, baseURL, apiKey string) (resolvedModel, resolvedBaseURL, resolvedAPIKey string) {
	resolvedModel = firstNonEmpty(model, os.Getenv("TINY_HARNESS_MODEL"), os.Getenv("OPENAI_MODEL"), DefaultModel)
	resolvedBaseURL = firstNonEmpty(baseURL, os.Getenv("TINY_HARNESS_BASE_URL"), os.Getenv("OPENAI_BASE_URL"), DefaultBaseURL)
	resolvedAPIKey = firstNonEmpty(apiKey, os.Getenv("TINY_HARNESS_API_KEY"), os.Getenv("OPENAI_API_KEY"), DefaultAPIKey)
	return resolvedModel, resolvedBaseURL, resolvedAPIKey
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// RunMicro executes the Go-test-backed micro tasks serially and writes a JSON
// report. It returns the report and the path it was written to.
func RunMicro(ctx context.Context, opts MicroOptions, hooks MicroHooks) (SuiteReport, string, error) {
	model, baseURL, apiKey := ResolveEndpoint(opts.Model, opts.BaseURL, opts.APIKey)
	if hooks.OnBegin != nil {
		hooks.OnBegin(model, len(DefaultSuite()))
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
	report := runner.RunSuite(ctx, DefaultSuite())
	path := opts.Output
	if path == "" {
		path = filepath.Join("benchmark-results", time.Now().Format("20060102-150405")+".json")
	}
	if err := WriteReport(path, report); err != nil {
		return report, path, err
	}
	return report, path, nil
}

// RunSwebench generates official-format SWE-bench predictions and per-task
// metrics. It never grades resolved status; official Docker grading is
// separate. It returns the report along with the metrics and predictions paths.
func RunSwebench(ctx context.Context, opts SwebenchOptions, hooks SWEHooks) (SWEReport, string, string, error) {
	model, baseURL, apiKey := ResolveEndpoint(opts.Model, opts.BaseURL, opts.APIKey)
	dataPath := opts.Data
	if dataPath == "" {
		path, err := FetchSWEDataset(ctx, nil, opts.DatasetURL, "benchmark-data")
		if err != nil {
			return SWEReport{}, "", "", err
		}
		dataPath = path
	}
	instances, err := LoadSWEInstances(dataPath)
	if err != nil {
		return SWEReport{}, "", "", err
	}
	instances, err = SelectSWEInstances(instances, opts.Instance, opts.Limit)
	if err != nil {
		return SWEReport{}, "", "", err
	}
	runID := time.Now().Format("20060102-150405")
	workRoot := opts.WorkRoot
	if workRoot == "" {
		workRoot = filepath.Join("benchmark-workspaces", "swebench", runID)
	}
	output := opts.Output
	if output == "" {
		output = filepath.Join("benchmark-results", "swebench-"+runID+".json")
	}
	predictions := opts.Predictions
	if predictions == "" {
		predictions = output[:len(output)-len(filepath.Ext(output))] + ".predictions.jsonl"
	}
	if hooks.OnBegin != nil {
		hooks.OnBegin(model, len(instances))
	}
	runner := SWERunner{
		Model: model,
		NewProvider: func() llm.Provider {
			return newProvider(baseURL, apiKey, model)
		},
		Options: SWEOptions{
			WorkRoot: workRoot,
			MaxTurns: opts.MaxTurns,
			Timeout:  time.Duration(opts.Timeout) * time.Second,
			Feedback: opts.Feedback,
		},
		OnStart:  hooks.OnStart,
		OnResult: hooks.OnResult,
	}
	report, err := runner.Generate(ctx, instances, predictions)
	if err != nil {
		return report, output, predictions, err
	}
	if err := WriteSWEReport(output, report); err != nil {
		return report, output, predictions, err
	}
	return report, output, predictions, nil
}
