// Command tiny-agent is a single-task CLI compiled into a Linux binary and
// uploaded into Terminal-Bench containers by the Harbor adapter. It reads a
// task instruction, runs the harness against a model endpoint, and writes the
// final response to a log file that Harbor reads back.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/llm/provider"
	"github.com/boy-hack/tiny-go-harness/tools"
)

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func main() {
	instruction := flag.String("instruction", "", "任务指令；为空时从 stdin 读取")
	workDir := flag.String("workdir", "/workspace", "容器内工作目录")
	logPath := flag.String("log", "/logs/agent/tiny-agent.log", "最终输出日志路径")
	baseURL := flag.String("base-url", envOr("TINY_HARNESS_BASE_URL", "http://host.docker.internal:3425/v1"), "OpenAI 兼容端点，需包含 /v1")
	apiKey := flag.String("api-key", envOr("TINY_HARNESS_API_KEY", "local"), "API Key")
	model := flag.String("model", envOr("TINY_HARNESS_MODEL", "group/free"), "模型名")
	flag.Parse()

	task := strings.TrimSpace(*instruction)
	if task == "" {
		data, err := io.ReadAll(os.Stdin)
		if err == nil {
			task = strings.TrimSpace(string(data))
		}
	}
	if task == "" {
		fmt.Fprintln(os.Stderr, "tiny-agent: empty instruction")
		os.Exit(2)
	}
	if err := os.MkdirAll(*workDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	agent, err := harness.New(harness.Config{
		Provider: provider.NewOpenAIProvider(*baseURL, *apiKey, *model),
		Tools:    tools.NewRegistry(tools.Local(*workDir)...),
		WorkDir:  *workDir,
		MaxTurns: 50,
	}, task)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer agent.Close()

	var final string
	var runErr error
	for event := range agent.Run(context.Background()) {
		switch event := event.(type) {
		case harness.MessageUpdate:
			if event.Delta.Type == llm.EventTextDelta {
				fmt.Print(event.Delta.Text)
			}
		case harness.FinalResponse:
			final = event.Text
		case harness.AgentEnd:
			runErr = event.Error
		}
	}

	// Reaching the turn budget is a normal termination for the harness loop,
	// not a process failure. Terminal-Bench grades filesystem artifacts via its
	// own verifier, so surface it as a non-zero exit only for hard failures such
	// as provider or setup errors.
	softErr := runErr != nil &&
		(strings.HasPrefix(runErr.Error(), "reached ") ||
			strings.HasPrefix(runErr.Error(), "goal not achieved"))

	var output strings.Builder
	if runErr != nil {
		output.WriteString("error: ")
		output.WriteString(runErr.Error())
		output.WriteString("\n")
	}
	output.WriteString(final)
	output.WriteString("\n")

	if err := os.MkdirAll(filepath.Dir(*logPath), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(*logPath, []byte(output.String()), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println()
	if runErr != nil && !softErr {
		os.Exit(1)
	}
}
