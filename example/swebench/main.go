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
	data := flag.String("data", "", "本地 SWE-bench JSON/JSONL；为空时下载 Lite 前 100 题并缓存")
	datasetURL := flag.String("dataset-url", "", "Hugging Face datasets-server JSON rows URL")
	instance := flag.String("instance", "", "只运行指定 instance_id")
	limit := flag.Int("limit", 1, "最多运行多少题；0 表示全部")
	workRoot := flag.String("work-root", "", "补丁工作区根目录，默认 benchmark-workspaces/swebench/<时间>")
	output := flag.String("output", "", "指标 JSON 路径，默认 benchmark-results/swebench-<时间>.json")
	predictions := flag.String("predictions", "", "官方预测 JSONL 路径，默认与指标文件同名")
	flag.Parse()
	if err := run(*data, *datasetURL, *instance, *limit, *workRoot, *output, *predictions); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dataPath, datasetURL, instanceID string, limit int, workRoot, output, predictions string) error {
	ctx := context.Background()
	if dataPath == "" {
		path, err := eval.FetchSWEDataset(ctx, nil, datasetURL, "benchmark-data")
		if err != nil {
			return err
		}
		dataPath = path
	}
	instances, err := eval.LoadSWEInstances(dataPath)
	if err != nil {
		return err
	}
	instances, err = eval.SelectSWEInstances(instances, instanceID, limit)
	if err != nil {
		return err
	}
	runID := time.Now().Format("20060102-150405")
	if workRoot == "" {
		workRoot = filepath.Join("benchmark-workspaces", "swebench", runID)
	}
	if output == "" {
		output = filepath.Join("benchmark-results", "swebench-"+runID+".json")
	}
	if predictions == "" {
		predictions = output[:len(output)-len(filepath.Ext(output))] + ".predictions.jsonl"
	}
	runner := eval.SWERunner{
		Model: localModel,
		NewProvider: func() llm.Provider {
			return provider.NewOpenAIProvider(localBaseURL, localAPIKey, localModel)
		},
		Options: eval.SWEOptions{WorkRoot: workRoot},
		OnStart: func(instance eval.SWEInstance) {
			fmt.Printf("\n>>> 开始 [%s] %s\n", instance.InstanceID, instance.Repo)
		},
		OnResult: printResult,
	}
	fmt.Printf("生成 SWE-bench 补丁 | 模型: %s | 用例: %d\n", localModel, len(instances))
	report, err := runner.Generate(ctx, instances, predictions)
	if err != nil {
		return err
	}
	if err := eval.WriteSWEReport(output, report); err != nil {
		return err
	}
	fmt.Println("\n================ 补丁生成汇总 ================")
	fmt.Printf("生成: %d/%d | 失败: %d | 总耗时: %.2fs\n", report.Generated, report.Total, report.Failed, float64(report.DurationMs)/1000)
	fmt.Printf("Token: %d | 轮数: %d | 工具: %d 次，失败 %d 次\n", report.Usage.Total, report.Turns, report.ToolCalls, report.ToolFailures)
	fmt.Printf("指标报告: %s\n官方预测: %s\n", output, predictions)
	fmt.Println("注意：Generated 不代表 Resolved，请使用官方 Docker Harness 判分。")
	if report.Failed > 0 {
		return fmt.Errorf("%d 道题未能生成补丁", report.Failed)
	}
	return nil
}

func printResult(result eval.SWEResult) {
	status := "已生成"
	if !result.Generated {
		status = "失败"
	}
	fmt.Printf("[%s] %s | 耗时 %.2fs | 轮数 %d | Token %d | 工具 %d 次，失败 %d 次 | 补丁 %d 字节\n",
		result.InstanceID, status, float64(result.DurationMs)/1000, result.Turns,
		result.Usage.Total, result.ToolCalls, result.ToolFailures, result.PatchBytes)
	if result.Error != "" {
		fmt.Printf("阶段: %s | 错误: %s\n", result.Stage, result.Error)
	}
}
