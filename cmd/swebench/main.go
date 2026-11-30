// Command swebench is a dedicated SWE-bench patch-generation entry point. It
// shares the same runner and defaults as cmd/bench -suite swebench.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/boy-hack/tiny-go-harness/eval"
)

func main() {
	data := flag.String("data", "", "本地 SWE-bench JSON/JSONL；为空时下载 Lite 前 100 题并缓存")
	datasetURL := flag.String("dataset-url", "", "Hugging Face datasets-server JSON rows URL")
	model := flag.String("model", "", "模型名（默认读 TINY_HARNESS_MODEL/OPENAI_MODEL，否则 "+eval.DefaultModel+"）")
	baseURL := flag.String("base-url", "", "OpenAI 兼容端点（默认读 TINY_HARNESS_BASE_URL/OPENAI_BASE_URL，否则 "+eval.DefaultBaseURL+"）")
	apiKey := flag.String("api-key", "", "API Key（默认读 TINY_HARNESS_API_KEY/OPENAI_API_KEY，否则 "+eval.DefaultAPIKey+"）")
	instance := flag.String("instance", "", "只运行指定 instance_id")
	limit := flag.Int("limit", 1, "最多运行多少题；0 表示全部")
	maxTurns := flag.Int("max-turns", 0, "每题最大轮数；0 使用默认 199")
	timeout := flag.Int("timeout", 0, "每题超时秒数；0 使用默认 7200")
	feedback := flag.String("feedback", "", "失败反馈文本文件路径（重试时把上次失败原因回灌给 agent）")
	workRoot := flag.String("work-root", "", "补丁工作区根目录，默认 benchmark-workspaces/swebench/<时间>")
	output := flag.String("output", "", "指标 JSON 路径，默认 benchmark-results/swebench-<时间>.json")
	predictions := flag.String("predictions", "", "官方预测 JSONL 路径，默认与指标文件同名")
	flag.Parse()

	report, outputPath, predictionsPath, err := eval.RunSwebench(context.Background(), eval.SwebenchOptions{
		Model:       *model,
		BaseURL:     *baseURL,
		APIKey:      *apiKey,
		Data:        *data,
		DatasetURL:  *datasetURL,
		Instance:    *instance,
		Limit:       *limit,
		MaxTurns:    *maxTurns,
		Timeout:     *timeout,
		Feedback:    *feedback,
		WorkRoot:    *workRoot,
		Output:      *output,
		Predictions: *predictions,
	}, eval.SWEHooks{
		OnBegin:  printSWEBegin,
		OnStart:  printSWEStart,
		OnResult: printSWEResult,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	printSWESummary(report)
	fmt.Printf("指标报告: %s\n官方预测: %s\n", outputPath, predictionsPath)
	fmt.Println("注意：Generated 不代表 Resolved，请使用官方 Docker Harness 判分。")
	if report.Failed > 0 {
		fmt.Fprintf(os.Stderr, "%d 道题未能生成补丁\n", report.Failed)
		os.Exit(1)
	}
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
