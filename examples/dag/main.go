package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/harness/dag"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/llm/provider"
	"github.com/boy-hack/tiny-go-harness/tools"
)

const (
	localBaseURL = "http://127.0.0.1:3425/v1"
	localAPIKey  = "local"
	localModel   = "glm-5.3"
	task         = "编写冒泡排序算法的 Go 文件，并补充表驱动测试使其通过 go test"
)

func envOr(keys []string, fallback string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}
	return fallback
}

func main() {
	log.SetFlags(0)
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	workDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("获取工作目录: %w", err)
	}
	baseURL := envOr([]string{"TINY_HARNESS_BASE_URL", "OPENAI_BASE_URL"}, localBaseURL)
	apiKey := envOr([]string{"TINY_HARNESS_API_KEY", "OPENAI_API_KEY"}, localAPIKey)
	modelName := envOr([]string{"TINY_HARNESS_MODEL", "OPENAI_MODEL"}, localModel)
	model := provider.NewOpenAIProvider(baseURL, apiKey, modelName)
	registry := tools.NewRegistry(tools.Local(workDir)...)

	runner, err := dag.NewRunner(dag.Config{
		Provider:       model,
		Tools:          registry,
		WorkDir:        workDir,
		Goal:           task,
		ExpectedResult: "go test 通过",
		GenerateHTML:   true,
		HTMLPath:       filepath.Join(workDir, "graph.html"),
	})
	if err != nil {
		return fmt.Errorf("初始化 DAG runner: %w", err)
	}

	var end dag.RunEnd
	for event := range runner.Run(context.Background()) {
		switch event := event.(type) {
		case dag.Seeded:
			fmt.Printf("[图] 已播种 begin=%s end=%s bootstrap=%s\n", event.BeginID, event.EndID, event.BootstrapID)
		case dag.PhaseStarted:
			fmt.Printf("[阶段] %s 开始\n", event.Phase)
		case dag.PhaseEnded:
			fmt.Printf("[阶段] %s 结束\n", event.Phase)
		case dag.GraphUpdated:
			fmt.Printf("[图] %s\n", event.Run.Summary)
		case dag.AgentEvent:
			switch ev := event.Event.(type) {
			case harness.MessageUpdate:
				if ev.Delta.Type == llm.EventTextDelta {
					fmt.Print(ev.Delta.Text)
				}
			}
		case dag.RunEnd:
			end = event
		}
	}
	fmt.Printf("\n[DAG] 成功=%t", end.Success)
	if end.Error != nil {
		fmt.Printf(" 错误=%v", end.Error)
	}
	fmt.Printf("\n[DAG] 图状态: %s\n", filepath.Join(workDir, "graph.yaml"))
	if end.HTMLPath != "" {
		fmt.Printf("[DAG] 图快照: %s\n", end.HTMLPath)
	}
	if end.Error != nil && !end.Success {
		return end.Error
	}
	return nil
}
