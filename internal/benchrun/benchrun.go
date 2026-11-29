// Package benchrun wires the eval package into the benchmark CLI entry points.
// It is shared by example/bench and example/swebench so that provider defaults
// and report formatting stay consistent across every benchmark suite.
package benchrun

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/boy-hack/tiny-go-harness/eval"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/llm/provider"
)

const (
	DefaultBaseURL = "http://127.0.0.1:3425/v1"
	DefaultAPIKey  = "local"
	DefaultModel   = "group/free"
)

// NewProvider returns an OpenAI-compatible provider for the configured endpoint.
func NewProvider(baseURL, apiKey, model string) llm.Provider {
	return provider.NewOpenAIProvider(baseURL, apiKey, model)
}

// MicroOptions controls a run of eval.DefaultSuite.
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
}

// RunMicro executes the two Go-test-backed micro tasks serially and writes a
// JSON report. It returns an error when cases fail so callers can exit non-zero.
func RunMicro(ctx context.Context, opts MicroOptions) error {
	model := opts.Model
	if model == "" {
		model = DefaultModel
	}
	baseURL := opts.BaseURL
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	apiKey := opts.APIKey
	if apiKey == "" {
		apiKey = DefaultAPIKey
	}
	runner := eval.Runner{
		Model: model,
		NewProvider: func() llm.Provider {
			return NewProvider(baseURL, apiKey, model)
		},
		WorkRoot:    "benchmark-workspaces",
		KeepWorkDir: opts.Keep,
		OnStart: func(testCase eval.TestCase) {
			fmt.Printf("\n>>> 开始 [%s] %s\n", testCase.ID, testCase.Name)
		},
		OnResult: printMicroResult,
	}
	fmt.Printf("开始 Benchmark | 模型: %s | 用例: %d\n", model, len(eval.DefaultSuite()))
	report := runner.RunSuite(ctx, eval.DefaultSuite())
	printMicroSummary(report)
	path := opts.Output
	if path == "" {
		path = filepath.Join("benchmark-results", time.Now().Format("20060102-150405")+".json")
	}
	if err := eval.WriteReport(path, report); err != nil {
		return err
	}
	fmt.Printf("JSON 报告: %s\n", path)
	if report.Failed > 0 {
		return fmt.Errorf("%d 道题未通过", report.Failed)
	}
	return nil
}

// RunSwebench generates official-format SWE-bench predictions and per-task
// metrics. It never grades resolved status; official Docker grading is separate.
func RunSwebench(ctx context.Context, opts SwebenchOptions) error {
	model := opts.Model
	if model == "" {
		model = DefaultModel
	}
	baseURL := opts.BaseURL
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	apiKey := opts.APIKey
	if apiKey == "" {
		apiKey = DefaultAPIKey
	}
	dataPath := opts.Data
	if dataPath == "" {
		path, err := eval.FetchSWEDataset(ctx, nil, opts.DatasetURL, "benchmark-data")
		if err != nil {
			return err
		}
		dataPath = path
	}
	instances, err := eval.LoadSWEInstances(dataPath)
	if err != nil {
		return err
	}
	instances, err = eval.SelectSWEInstances(instances, opts.Instance, opts.Limit)
	if err != nil {
		return err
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
	runner := eval.SWERunner{
		Model: model,
		NewProvider: func() llm.Provider {
			return NewProvider(baseURL, apiKey, model)
		},
		Options: eval.SWEOptions{
			WorkRoot: workRoot,
			MaxTurns: opts.MaxTurns,
			Timeout:  time.Duration(opts.Timeout) * time.Second,
		},
		OnStart: func(instance eval.SWEInstance) {
			fmt.Printf("\n>>> 开始 [%s] %s\n", instance.InstanceID, instance.Repo)
		},
		OnResult: printSWEResult,
	}
	fmt.Printf("生成 SWE-bench 补丁 | 模型: %s | 用例: %d\n", model, len(instances))
	report, err := runner.Generate(ctx, instances, predictions)
	if err != nil {
		return err
	}
	if err := eval.WriteSWEReport(output, report); err != nil {
		return err
	}
	printSWESummary(report)
	fmt.Printf("指标报告: %s\n官方预测: %s\n", output, predictions)
	fmt.Println("注意：Generated 不代表 Resolved，请使用官方 Docker Harness 判分。")
	if report.Failed > 0 {
		return fmt.Errorf("%d 道题未能生成补丁", report.Failed)
	}
	return nil
}

// PrintTbenchHelp explains how to run Terminal-Bench because it needs Docker
// and the Harbor CLI, which cannot be driven directly from this Go process.
func PrintTbenchHelp() {
	fmt.Println("Terminal-Bench 需要 Docker + Harbor，无法在 Go 进程内直接编排，请按以下步骤运行：")
	fmt.Println("1. 编译 Linux 二进制: GOOS=linux GOARCH=amd64 go build -o example/tbench/bin/tiny-agent ./example/tbench")
	fmt.Println("2. 安装 Harbor: 见 example/tbench/README.md")
	fmt.Println("3. 运行: harbor run -p <task.toml> -m openai/gpt-5 --agent-import-path bench.harbor.tiny_harness_agent:TinyHarnessAgent")
	fmt.Println("详细说明: example/tbench/README.md")
}

func printMicroResult(result eval.TestResult) {
	status := "通过"
	if !result.Passed {
		status = "失败"
	}
	fmt.Printf("\n[%s] %s | %s\n", result.TestCaseID, status, result.Name)
	fmt.Printf("耗时: %.2fs (Agent %.2fs，验收 %.2fs) | 轮数: %d\n",
		float64(result.DurationMs)/1000, float64(result.AgentDurationMs)/1000,
		float64(result.ValidationMs)/1000, result.Turns)
	fmt.Printf("Token: %d (输入 %d，输出 %d，缓存读 %d，缓存写 %d，推理 %d)\n",
		result.Usage.Total, result.Usage.Input, result.Usage.Output,
		result.Usage.CacheRead, result.Usage.CacheWrite, result.Usage.Reasoning)
	fmt.Printf("缓存命中率: %.1f%% | 缓存服务占比: %.1f%%\n",
		result.Usage.CacheHitRate*100, result.Usage.CacheServedRatio*100)
	fmt.Printf("工具: %d 次，失败 %d 次，累计 %.2fs | 模型重试: %d | 压缩: %d\n",
		result.ToolCalls, result.ToolFailures, float64(result.ToolDurationMs)/1000,
		result.LLMRetries, result.Compactions)
	for _, tool := range result.Tools {
		fmt.Printf("  - %s: %d 次，失败 %d 次，%.2fs\n",
			tool.Name, tool.Calls, tool.Failures, float64(tool.DurationMs)/1000)
	}
	if result.ToolFailures > 0 {
		fmt.Printf("恢复成本: %d 轮，%d Token，%.2fs\n", result.Recovery.Turns,
			result.Recovery.Tokens, float64(result.Recovery.DurationMs)/1000)
	}
	if result.WorkDir != "" {
		fmt.Printf("工作区: %s\n", result.WorkDir)
	}
	if result.Error != "" {
		fmt.Printf("阶段: %s | 错误: %s\n", result.Stage, result.Error)
	}
	if result.ValidationOutput != "" {
		fmt.Printf("验收输出:\n%s\n", result.ValidationOutput)
	}
}

func printMicroSummary(report eval.SuiteReport) {
	fmt.Println("\n================ Benchmark 汇总 ================")
	fmt.Printf("通过: %d/%d | 成功率: %.1f%% | 总耗时: %.2fs\n",
		report.Passed, report.Total, report.PassRate*100, float64(report.DurationMs)/1000)
	fmt.Printf("Token: %d (输入 %d + 输出 %d + 缓存读 %d + 缓存写 %d)\n",
		report.Usage.Total, report.Usage.Input, report.Usage.Output, report.Usage.CacheRead, report.Usage.CacheWrite)
	fmt.Printf("缓存命中率: %.1f%% (缓存读 / 缓存读+缓存写) | 缓存服务占比: %.1f%% (缓存读 / 输入+缓存读)\n",
		report.Usage.CacheHitRate*100, report.Usage.CacheServedRatio*100)
	fmt.Printf("轮数: %d | 工具: %d 次，失败 %d 次 | 模型重试: %d | 压缩: %d\n",
		report.Turns, report.ToolCalls, report.ToolFailures, report.LLMRetries, report.Compactions)
}

func printSWEResult(result eval.SWEResult) {
	status := "已生成"
	if !result.Generated {
		status = "失败"
	}
	fmt.Printf("[%s] %s | 耗时 %.2fs | 轮数 %d | Token %d | 工具 %d 次，失败 %d 次 | 补丁 %d 字节\n",
		result.InstanceID, status, float64(result.DurationMs)/1000, result.Turns,
		result.Usage.Total, result.ToolCalls, result.ToolFailures, result.PatchBytes)
	fmt.Printf("  缓存命中率: %.1f%% | 缓存服务占比: %.1f%%\n",
		result.Usage.CacheHitRate*100, result.Usage.CacheServedRatio*100)
	if result.Error != "" {
		fmt.Printf("阶段: %s | 错误: %s\n", result.Stage, result.Error)
	}
}

func printSWESummary(report eval.SWEReport) {
	fmt.Println("\n================ 补丁生成汇总 ================")
	fmt.Printf("生成: %d/%d | 失败: %d | 总耗时: %.2fs\n", report.Generated, report.Total, report.Failed, float64(report.DurationMs)/1000)
	fmt.Printf("Token: %d | 轮数: %d | 工具: %d 次，失败 %d 次\n", report.Usage.Total, report.Turns, report.ToolCalls, report.ToolFailures)
	fmt.Printf("缓存命中率: %.1f%% | 缓存服务占比: %.1f%%\n",
		report.Usage.CacheHitRate*100, report.Usage.CacheServedRatio*100)
}
