// Command bench is the unified benchmark entry point. It dispatches to three
// suites through -suite: micro (Go-test-backed tasks), swebench (patch
// generation), and tbench (Terminal-Bench guidance, which requires Docker).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/boy-hack/tiny-go-harness/eval"
)

func main() {
	suite := flag.String("suite", "micro", "测试集: micro|swebench|swebench-dag|dag|tbench")
	model := flag.String("model", "", "模型名（默认读 TINY_HARNESS_MODEL/OPENAI_MODEL，否则 "+eval.DefaultModel+"）")
	baseURL := flag.String("base-url", "", "OpenAI 兼容端点（默认读 TINY_HARNESS_BASE_URL/OPENAI_BASE_URL，否则 "+eval.DefaultBaseURL+"）")
	apiKey := flag.String("api-key", "", "API Key（默认读 TINY_HARNESS_API_KEY/OPENAI_API_KEY，否则 "+eval.DefaultAPIKey+"）")

	// micro flags
	output := flag.String("output", "", "micro JSON 报告路径，默认 benchmark-results/<时间>.json")
	keep := flag.Bool("keep", true, "保留每道题的独立工作区")

	// swebench flags
	data := flag.String("data", "", "本地 SWE-bench JSON/JSONL；为空时下载 Lite 前 100 题并缓存")
	datasetURL := flag.String("dataset-url", "", "Hugging Face datasets-server JSON rows URL")
	instance := flag.String("instance", "", "只运行指定 instance_id")
	limit := flag.Int("limit", 1, "swebench 最多运行多少题；dag 在显式传入时同样生效；0 表示全部")
	maxTurns := flag.Int("max-turns", 0, "swebench 每题最大轮数；0 使用默认 199")
	timeout := flag.Int("timeout", 0, "swebench 每题超时秒数；0 使用默认 7200")
	gradeTimeout := flag.Int("grade-timeout", 0, "swebench-dag 判分超时秒数；0 使用默认 1800")
	trace := flag.String("trace", "", "swebench-dag 每阶段 JSONL 事件追踪路径；为空不写")

	flag.Parse()
	limitSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "limit" {
			limitSet = true
		}
	})

	ctx := context.Background()
	var err error
	switch *suite {
	case "micro":
		report, path, runErr := eval.RunMicro(ctx, eval.MicroOptions{
			Model:   *model,
			BaseURL: *baseURL,
			APIKey:  *apiKey,
			Output:  *output,
			Keep:    *keep,
		}, eval.MicroHooks{
			OnBegin:  printMicroBegin,
			OnStart:  printMicroStart,
			OnResult: printMicroResult,
		})
		if runErr != nil {
			fmt.Fprintln(os.Stderr, runErr)
			os.Exit(1)
		}
		printMicroSummary(report)
		fmt.Printf("JSON 报告: %s\n", path)
		if report.Failed > 0 {
			err = fmt.Errorf("%d 道题未通过", report.Failed)
		}
	case "dag":
		dagLimit := 0
		if limitSet {
			dagLimit = *limit
		}
		report, path, runErr := eval.RunDAG(ctx, eval.DAGOptions{
			Model:   *model,
			BaseURL: *baseURL,
			APIKey:  *apiKey,
			Output:  *output,
			Keep:    *keep,
			Limit:   dagLimit,
		}, eval.DAGHooks{
			OnBegin:  printDAGBegin,
			OnStart:  printMicroStart,
			OnResult: printMicroResult,
		})
		if runErr != nil {
			fmt.Fprintln(os.Stderr, runErr)
			os.Exit(1)
		}
		printMicroSummary(report)
		fmt.Printf("JSON 报告: %s\n", path)
		if report.Failed > 0 {
			err = fmt.Errorf("%d 道题未通过", report.Failed)
		}
	case "swebench":
		report, outputPath, predictionsPath, runErr := eval.RunSwebench(ctx, eval.SwebenchOptions{
			Model:      *model,
			BaseURL:    *baseURL,
			APIKey:     *apiKey,
			Data:       *data,
			DatasetURL: *datasetURL,
			Instance:   *instance,
			Limit:      *limit,
			MaxTurns:   *maxTurns,
			Timeout:    *timeout,
		}, eval.SWEHooks{
			OnBegin:  printSWEBegin,
			OnStart:  printSWEStart,
			OnResult: printSWEResult,
		})
		if runErr != nil {
			fmt.Fprintln(os.Stderr, runErr)
			os.Exit(1)
		}
		printSWESummary(report)
		fmt.Printf("指标报告: %s\n官方预测: %s\n", outputPath, predictionsPath)
		fmt.Println("注意：Generated 不代表 Resolved，请使用官方 Docker Harness 判分。")
		if report.Failed > 0 {
			err = fmt.Errorf("%d 道题未能生成补丁", report.Failed)
		}
	case "swebench-dag":
		report, outputPath, predictionsPath, runErr := eval.RunSwebenchDAG(ctx, eval.SWEDAGOptions{
			Model:        *model,
			BaseURL:      *baseURL,
			APIKey:       *apiKey,
			Data:         *data,
			DatasetURL:   *datasetURL,
			Instance:     *instance,
			Limit:        *limit,
			MaxTurns:     *maxTurns,
			Timeout:      time.Duration(*timeout) * time.Second,
			GradeTimeout: time.Duration(*gradeTimeout) * time.Second,
			TracePath:    *trace,
		}, eval.SWEDAGHooks{
			OnBegin:  printSWEDAGBegin,
			OnStart:  printSWEDAGStart,
			OnResult: printSWEDAGResult,
		})
		if runErr != nil {
			fmt.Fprintln(os.Stderr, runErr)
			os.Exit(1)
		}
		printSWEDAGSummary(report)
		fmt.Printf("指标报告: %s\n官方预测: %s\n", outputPath, predictionsPath)
		if report.Resolved < report.Total {
			err = fmt.Errorf("%d/%d 道题未 Resolved", report.Total-report.Resolved, report.Total)
		}
	case "tbench":
		printTbenchHelp()
		return
	default:
		fmt.Fprintf(os.Stderr, "未知测试集 %q：可选 micro|swebench|swebench-dag|dag|tbench\n", *suite)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func printMicroBegin(model string, count int) {
	fmt.Printf("开始 Benchmark | 模型: %s | 用例: %d\n", model, count)
}

func printDAGBegin(model string, count int) {
	fmt.Printf("开始 DAG Benchmark | 模型: %s | 用例: %d\n", model, count)
}

func printMicroStart(testCase eval.TestCase) {
	fmt.Printf("\n>>> 开始 [%s] %s\n", testCase.ID, testCase.Name)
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

func printSWEBegin(model string, count int) {
	fmt.Printf("生成 SWE-bench 补丁 | 模型: %s | 用例: %d\n", model, count)
}

func printSWEStart(instance eval.SWEInstance) {
	fmt.Printf("\n>>> 开始 [%s] %s\n", instance.InstanceID, instance.Repo)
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

func printSWEDAGBegin(model string, count int) {
	fmt.Printf("DAG 模式运行 SWE-bench | 模型: %s | 用例: %d\n", model, count)
}

func printSWEDAGStart(instance eval.SWEDAGInstance) {
	fmt.Printf("\n>>> 开始 [%s] %s\n", instance.InstanceID, instance.Repo)
}

func printSWEDAGResult(result eval.SWEDAGResult) {
	status := "Resolved"
	if result.Error != "" {
		status = "失败"
	} else if !result.Resolved {
		status = "未 Resolved"
	}
	fmt.Printf("[%s] %s | 耗时 %.2fs | 轮数 %d | Token %d | 工具 %d 次，失败 %d 次 | 补丁 %d 字节\n",
		result.InstanceID, status, float64(result.DurationMs)/1000, result.Turns,
		result.Usage.Total, result.ToolCalls, result.ToolFailures, result.PatchBytes)
	fmt.Printf("  缓存命中率: %.1f%% | 缓存服务占比: %.1f%%\n",
		result.Usage.CacheHitRate*100, result.Usage.CacheServedRatio*100)
	if result.Error != "" {
		fmt.Printf("阶段: %s | 错误: %s\n", result.Stage, result.Error)
	}
	if result.ValidationOutput != "" {
		fmt.Printf("  判分输出:\n%s\n", result.ValidationOutput)
	}
}

func printSWEDAGSummary(report eval.SWEDAGReport) {
	fmt.Println("\n================ DAG SWE-bench 汇总 ================")
	fmt.Printf("Resolved: %d/%d | 生成补丁: %d | 失败: %d | 总耗时: %.2fs\n",
		report.Resolved, report.Total, report.Generated, report.Failed, float64(report.DurationMs)/1000)
	fmt.Printf("Token: %d | 轮数: %d | 工具: %d 次，失败 %d 次\n",
		report.Usage.Total, report.Turns, report.ToolCalls, report.ToolFailures)
	fmt.Printf("缓存命中率: %.1f%% | 缓存服务占比: %.1f%%\n",
		report.Usage.CacheHitRate*100, report.Usage.CacheServedRatio*100)
}

func printTbenchHelp() {
	fmt.Println("Terminal-Bench 需要 Docker + Harbor，无法在 Go 进程内直接编排，请按以下步骤运行：")
	fmt.Println("1. 编译 Linux 二进制: GOOS=linux GOARCH=amd64 go build -o examples/tbench/bin/tiny-agent ./examples/tbench")
	fmt.Println("2. 安装 Harbor: 见 examples/tbench/README.md")
	fmt.Println("3. 运行: harbor run -p <task.toml> -m openai/gpt-5 --agent-import-path bench.harbor.tiny_harness_agent:TinyHarnessAgent")
	fmt.Println("详细说明: examples/tbench/README.md")
}
