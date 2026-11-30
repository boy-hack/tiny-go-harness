package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	"github.com/boy-hack/tiny-go-harness/compaction"
	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/llm/provider"
	"github.com/boy-hack/tiny-go-harness/tools"
)

const (
	localBaseURL = "http://127.0.0.1:3425/v1"
	localAPIKey  = "local"
	localModel   = "glm-5.3"
	task         = "编写冒泡排序算法的go文件"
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
	model := envOr([]string{"TINY_HARNESS_MODEL", "OPENAI_MODEL"}, localModel)
	provider := provider.NewOpenAIProvider(baseURL, apiKey, model)
	registry := tools.NewRegistry(tools.Local(workDir)...)

	agent, err := harness.New(harness.Config{
		Provider:   provider,
		Tools:      registry,
		WorkDir:    workDir,
		Compaction: compaction.Window,
		MaxTurns:   20,
	}, task)
	if err != nil {
		return fmt.Errorf("初始化 harness: %w", err)
	}
	defer agent.Close()

	var final string
	for event := range agent.Run(context.Background()) {
		switch event := event.(type) {
		case harness.MessageUpdate:
			if event.Delta.Type == llm.EventTextDelta {
				fmt.Print(event.Delta.Text)
			} else if event.Delta.Type == llm.EventThinkingDelta {
				fmt.Printf("[think] %s", event.Delta.Text)
			}
		case harness.ToolStart:
			fmt.Printf("\n[工具] %s %s\n", event.Name, event.Args)
		case harness.ToolEnd:
			fmt.Printf("[工具结束] %s，成功=%t\n", event.Name, !event.IsError)
		case harness.LLMRetry:
			fmt.Printf("\n[模型重试] 第 %d/%d 次: %s\n", event.Attempt, event.Max, event.Error)
		case harness.CompactStart:
			fmt.Printf("\n[上下文压缩] 压缩前约 %d tokens\n", event.Tokens)
		case harness.CompactEnd:
			fmt.Printf("[上下文压缩] 保留 %d 条消息\n", event.Kept)
		case harness.FinalResponse:
			final = event.Text
		case harness.AgentEnd:
			fmt.Printf("\n最终输出:\n%s\n", final)
			return event.Error
		}
	}
	return errors.New("harness 事件流未返回 AgentEnd")
}
