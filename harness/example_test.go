package harness_test

import (
	"context"
	"fmt"

	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/llm/provider"
	"github.com/boy-hack/tiny-go-harness/tools"
)

func Example() {
	model := provider.NewOpenAIProvider("https://api.openai.com/v1", "api-key", "gpt-5.2")
	agent, err := harness.New(harness.Config{
		Provider: model,
		WorkDir:  ".",
		Tools:    tools.NewRegistry(tools.Local(".")...),
	}, "Summarize this repository.")
	if err != nil {
		return
	}
	defer agent.Close()

	for event := range agent.Run(context.Background()) {
		if update, ok := event.(harness.MessageUpdate); ok && update.Delta.Type == llm.EventTextDelta {
			fmt.Print(update.Delta.Text)
		}
	}
}
