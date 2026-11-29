package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/boy-hack/tiny-go-harness/eval"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/llm/provider"
)

const (
	localBaseURL = "http://127.0.0.1:3425/v1"
	localAPIKey  = "local"
	localModel   = "workbuddy/glm-5.3-flash-ioa"
)

func main() {
	output := flag.String("output", "", "JSON 报告路径，默认 benchmark-results/<时间>.json")
	keep := flag.Bool("keep", true, "保留每道题的独立工作区")
	flag.Parse()
	runner := eval.Runner{
		Model: localModel,
		NewProvider: func() llm.Provider {
			return provider.NewOpenAIProvider(localBaseURL, localAPIKey, localModel)
		},
		WorkRoot:    "benchmark-workspaces",
		KeepWorkDir: *keep,
		OnStart: func(testCase eval.TestCase) {
			fmt.Printf("\n>>> 开始 [%s] %s\n", testCase.ID, testCase.Name)
		},
		OnResult: printResult,
	}
	fmt.Printf("开始 Benchmark | 模型: %s | 用例: %d\n", localModel, len(eval.DefaultSuite()))
	report := runner.RunSuite(context.Background(), eval.DefaultSuite())
	fmt.Println("\n================ Benchmark 汇总 ================")
	fmt.Printf("通过: %d/%d | 成功率: %.1f%% | 总耗时: %.2fs\n",
		report.Passed, report.Total, report.PassRate*100, float64(report.DurationMs)/1000)
	fmt.Printf("Token: %d (输入 %d + 输出 %d + 缓存读 %d + 缓存写 %d)\n",
		report.Usage.Total, report.Usage.Input, report.Usage.Output, report.Usage.CacheRead, report.Usage.CacheWrite)
	fmt.Printf("轮数: %d | 工具: %d 次，失败 %d 次 | 模型重试: %d | 压缩: %d\n",
		report.Turns, report.ToolCalls, report.ToolFailures, report.LLMRetries, report.Compactions)
	path := *output
	if path == "" {
		path = filepath.Join("benchmark-results", time.Now().Format("20060102-150405")+".json")
	}
	if err := eval.WriteReport(path, report); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("JSON 报告: %s\n", path)
	if report.Failed > 0 {
		os.Exit(1)
	}
}

func printResult(result eval.TestResult) {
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
