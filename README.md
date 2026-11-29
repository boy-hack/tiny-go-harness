# Tiny Go Harness

Tiny Go Harness is a small Go SDK for building tool-using agents. It provides a provider-neutral agent loop, streaming events, local tools, MCP tools, skills, subagents, and pluggable context compaction.

The module requires Go 1.26 or later.

## Install

```sh
go get github.com/boy-hack/tiny-go-harness@latest
```

## Quick Start

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/boy-hack/tiny-go-harness/harness"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/provider"
	"github.com/boy-hack/tiny-go-harness/tools"
)

func main() {
	workDir, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}

	model := provider.NewOpenAIProvider(
		"https://api.openai.com/v1",
		os.Getenv("OPENAI_API_KEY"),
		"gpt-5.2",
	)

	agent, err := harness.New(harness.Config{
		Provider: model,
		WorkDir:  workDir,
		Tools:    tools.NewRegistry(tools.Local(workDir)...),
	}, "Inspect this repository and summarize its structure.")
	if err != nil {
		log.Fatal(err)
	}
	defer agent.Close()

	for event := range agent.Run(context.Background()) {
		switch event := event.(type) {
		case harness.MessageUpdate:
			if event.Delta.Type == llm.EventTextDelta {
				fmt.Print(event.Delta.Text)
			}
		case harness.FinalResponse:
			// event.Text is the complete final assistant response.
			fmt.Println(event.Text)
		case harness.AgentEnd:
			if event.Error != nil {
				log.Fatal(event.Error)
			}
		}
	}
}
```

Never embed a real API key in source code. Use a secret manager or an environment variable in deployed applications.

## Configuration

`harness.Config` controls the agent:

| Field | Purpose |
| --- | --- |
| `Provider` | Required LLM implementation. |
| `WorkDir` | Working directory for local tools and the default system prompt. |
| `Tools` | Tool registry. A nil registry creates an empty one. |
| `Role` | Optional role name. The default is `coder`. |
| `SystemPrompt` | Replaces the role description and instructions. Tool, skill, and working-directory sections are still generated. |
| `ExtraInstructions` | Appends application-specific instructions to the selected role. |
| `Skills` | Optional skill manager; enables skill discovery and `read_skill`. |
| `Servers` | Connected MCP clients whose tools are registered automatically. |
| `Thinking`, `ReasoningEffort` | Optional model reasoning controls. |
| `Compaction` | Context compaction strategy. The default is `compaction.Window`. |
| `ContextWindow` | Optional override. By default it comes from `Provider.ModelLimits()`. |
| `MaxTurns` | Maximum model turns per run. Zero uses the default of 99. |
| `History` | Optional existing transcript. When set, automatic system-prompt creation is skipped. |

### Customize Instructions

Use `ExtraInstructions` when the built-in coding-agent behavior should remain:

```go
agent, err := harness.New(harness.Config{
	Provider:          model,
	WorkDir:           workDir,
	Tools:             tools.NewRegistry(tools.Local(workDir)...),
	ExtraInstructions: "Run gofmt and relevant Go tests before finishing.",
}, task)
```

Use `SystemPrompt` for a different agent identity or a custom base instruction:

```go
agent, err := harness.New(harness.Config{
	Provider:     model,
	SystemPrompt: "You are a read-only repository reviewer. Explain findings concisely.",
}, task)
```

Do not set `History` when you want the SDK to generate the system prompt. `SetHistory` has the same replacement behavior.

## Agent API

Create an agent with `harness.New(config, task)`. The optional task becomes the initial user turn. The returned `*harness.Agent` exposes:

| Function | Description |
| --- | --- |
| `Run(ctx) <-chan Event` | Runs the model/tool loop until a final answer, cancellation, or error. Always consume the channel until it closes. |
| `Steer(text)` | Queues an instruction that is inserted after tool execution while the run continues. |
| `FollowUp(text)` | Queues another user task to process after the current final assistant response. |
| `History() []llm.Turn` | Returns a copy of the current transcript. |
| `SetHistory(turns)` | Replaces the transcript, for example when restoring a session. |
| `Stats() llm.Usage` | Returns accumulated input, output, cache, and reasoning token counts. |
| `Close() error` | Closes MCP connections. It does not delete history or local files. |

An agent owns mutable run state. Do not run the same instance concurrently. Create a separate instance for independent sessions.

### Events

`Run` emits typed events rather than requiring a CLI:

- `AgentStart`, `TurnStart`, and `TurnEnd` describe loop progress.
- `MessageStart`, `MessageUpdate`, and `MessageEnd` carry model output. `MessageUpdate.Delta` uses `llm.EventTextDelta` or `llm.EventThinkingDelta` for incremental text.
- `FinalResponse` contains the final assistant `Message` and its complete `Text`. It is emitted once immediately before `AgentEnd`; `Text` is empty if the run ends without a final response.
- `ToolStart` and `ToolEnd` report tool calls, output, errors, and duration.
- `LLMRetry` reports retryable HTTP and network failures, including the attempt, delay, and status.
- `CompactStart` and `CompactEnd` report context compaction.
- `AgentEnd` is the terminal result with `Messages`, `Cost`, and `Error`.

## Tools

`tools.Local(workDir)` returns the standard local tools: `read_file`, `write_file`, `edit_file`, `bash`, `grep`, `glob`, and `ls`.

```go
registry := tools.NewRegistry(tools.Local(workDir)...)
```

Tools operate within `workDir`; file tools reject paths that resolve outside it. `read_file` accepts `offset=-1` to read from the beginning without a line-count limit, still subject to its byte limit. Bash uses the available system shell and returns combined stdout and stderr.

To select tools individually or tune one tool:

```go
registry := tools.NewRegistry(
	tools.NewReadFileTool(workDir, tools.ReadFileOptions{
		DefaultLines:   200,
		MaxLines:       2000,
		MaxOutputBytes: 64 << 10,
	}),
	tools.NewBashTool(workDir, tools.BashOptions{
		Timeout:        30 * time.Second,
		MaxOutputBytes: 64 << 10,
	}),
)
```

Implement `tools.BaseTool` to add a custom tool. Its `Definition` provides the name, description, and JSON schema; `Execute` receives the model's raw JSON arguments. `tools.NewAgentTool` adds delegated subagents through an `AgentRunner`; agents created by `harness.New` already register this integration.

## Providers

The `provider` package includes constructors for OpenAI-compatible, Anthropic, Gemini, DeepSeek, Grok, Kimi, MiniMax, and Zhipu APIs.

An OpenAI-compatible endpoint uses a base URL that includes `/v1`:

```go
model := provider.NewOpenAIProvider(baseURL, apiKey, modelName)
```

Provider structs expose optional HTTP client and retry settings. Implement `llm.Provider` to integrate another service. `ModelLimits` supplies the default output limit and context window; explicit request or harness settings take precedence.

## Compaction

Choose a compaction strategy with `Config.Compaction`:

- `compaction.Window`: incrementally summarizes older history while retaining a recent token window.
- `compaction.Elision`: reduces old tool output before summarizing old turns.
- `compaction.Boundary`: clears stale tool results and summarizes history before a recent boundary.

Compaction uses the configured provider when a summary is required. Model output defaults and token accounting are not persisted as a session database; the application owns storage and restoration through `History` and `SetHistory`.

## Skills and MCP

Use `skills.NewManager()`, then `AddDir` for a directory of skills or `AddSkill` for one `SKILL.md`. Pass the manager through `Config.Skills`.

MCP transports are available through `mcp.NewStdioTransport`, `mcp.NewHTTPTransport`, and `mcp.NewSSETransport`. Create a client with `mcp.NewClient`, call `Connect`, then pass it in `Config.Servers`. Tools use the name format `mcp__server__tool`. `Agent.Close` closes the configured clients.

## Example Command

`example/claw` is a minimal example, not a full CLI. Change its endpoint, model, and task constants to try the SDK:

```sh
go run ./example/claw
```

## Project Layout

```text
example/claw/   Minimal executable example
harness/        Agent loop, events, history, and subagent orchestration
llm/            Provider interface and provider-neutral message types
provider/       Model API implementations
tools/          Local, MCP, skill, and subagent tool adapters
compaction/     Compaction interface and built-in algorithms
mcp/            MCP client and transports
skills/         Skill discovery and loading
internal/       Private prompt assembly and implementation details
```

## Development

```sh
go test ./...
go vet ./...
go build ./example/claw
```
