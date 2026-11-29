// Command swebench is a dedicated SWE-bench patch-generation entry point. It
// shares the same runner and defaults as example/bench -suite swebench.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/boy-hack/tiny-go-harness/internal/benchrun"
)

func main() {
	data := flag.String("data", "", "本地 SWE-bench JSON/JSONL；为空时下载 Lite 前 100 题并缓存")
	datasetURL := flag.String("dataset-url", "", "Hugging Face datasets-server JSON rows URL")
	model := flag.String("model", benchrun.DefaultModel, "模型名（OpenAI 兼容端点）")
	baseURL := flag.String("base-url", benchrun.DefaultBaseURL, "OpenAI 兼容端点，需包含 /v1")
	apiKey := flag.String("api-key", benchrun.DefaultAPIKey, "API Key")
	instance := flag.String("instance", "", "只运行指定 instance_id")
	limit := flag.Int("limit", 1, "最多运行多少题；0 表示全部")
	maxTurns := flag.Int("max-turns", 0, "每题最大轮数；0 使用默认 50")
	timeout := flag.Int("timeout", 0, "每题超时秒数；0 使用默认 1800")
	workRoot := flag.String("work-root", "", "补丁工作区根目录，默认 benchmark-workspaces/swebench/<时间>")
	output := flag.String("output", "", "指标 JSON 路径，默认 benchmark-results/swebench-<时间>.json")
	predictions := flag.String("predictions", "", "官方预测 JSONL 路径，默认与指标文件同名")
	flag.Parse()

	if err := benchrun.RunSwebench(context.Background(), benchrun.SwebenchOptions{
		Model:       *model,
		BaseURL:     *baseURL,
		APIKey:      *apiKey,
		Data:        *data,
		DatasetURL:  *datasetURL,
		Instance:    *instance,
		Limit:       *limit,
		MaxTurns:    *maxTurns,
		Timeout:     *timeout,
		WorkRoot:    *workRoot,
		Output:      *output,
		Predictions: *predictions,
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
