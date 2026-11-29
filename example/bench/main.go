// Command bench is the unified benchmark entry point. It dispatches to three
// suites through -suite: micro (Go-test-backed tasks), swebench (patch
// generation), and tbench (Terminal-Bench guidance, which requires Docker).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/boy-hack/tiny-go-harness/internal/benchrun"
)

func main() {
	suite := flag.String("suite", "micro", "测试集: micro|swebench|tbench")
	model := flag.String("model", benchrun.DefaultModel, "模型名（OpenAI 兼容端点）")
	baseURL := flag.String("base-url", benchrun.DefaultBaseURL, "OpenAI 兼容端点，需包含 /v1")
	apiKey := flag.String("api-key", benchrun.DefaultAPIKey, "API Key")

	// micro flags
	output := flag.String("output", "", "micro JSON 报告路径，默认 benchmark-results/<时间>.json")
	keep := flag.Bool("keep", true, "保留每道题的独立工作区")

	// swebench flags
	data := flag.String("data", "", "本地 SWE-bench JSON/JSONL；为空时下载 Lite 前 100 题并缓存")
	datasetURL := flag.String("dataset-url", "", "Hugging Face datasets-server JSON rows URL")
	instance := flag.String("instance", "", "只运行指定 instance_id")
	limit := flag.Int("limit", 1, "swebench 最多运行多少题；0 表示全部")
	maxTurns := flag.Int("max-turns", 0, "swebench 每题最大轮数；0 使用默认 50")
	timeout := flag.Int("timeout", 0, "swebench 每题超时秒数；0 使用默认 1800")

	flag.Parse()

	ctx := context.Background()
	var err error
	switch *suite {
	case "micro":
		err = benchrun.RunMicro(ctx, benchrun.MicroOptions{
			Model:   *model,
			BaseURL: *baseURL,
			APIKey:  *apiKey,
			Output:  *output,
			Keep:    *keep,
		})
	case "swebench":
		err = benchrun.RunSwebench(ctx, benchrun.SwebenchOptions{
			Model:      *model,
			BaseURL:    *baseURL,
			APIKey:     *apiKey,
			Data:       *data,
			DatasetURL: *datasetURL,
			Instance:   *instance,
			Limit:      *limit,
			MaxTurns:   *maxTurns,
			Timeout:    *timeout,
		})
	case "tbench":
		benchrun.PrintTbenchHelp()
		return
	default:
		fmt.Fprintf(os.Stderr, "未知测试集 %q：可选 micro|swebench|tbench\n", *suite)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
