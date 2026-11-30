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
	"github.com/boy-hack/tiny-go-harness/llm/provider"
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
| `MaxConcurrentTools` | Maximum simultaneous tool calls within one turn. Zero uses the default of 10. Results retain the model's tool-call order. |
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

## DAG Mode

The `dag` package adds a directed-graph-of-agency run mode where the graph, not
the conversation, is the source of truth. A run succeeds only when the end node
is proved by a finding (`prove_end(finding id)`), never when the model merely
claims it is done.

```go
runner, err := dag.NewRunner(dag.Config{
    Provider:     model,
    Tools:        tools.NewRegistry(tools.Local(workDir)...),
    WorkDir:      workDir,
    Goal:         "implement and test the parser",
    GenerateHTML: true, // live, self-contained graph snapshot
})
for event := range runner.Run(context.Background()) {
    // switch on dag.Seeded, dag.PhaseStarted, dag.GraphUpdated, dag.RunEnd, ...
}
```

- Three phases: Bootstrap starts by doing, Execute claims exactly one Sub Goal,
  and Decide only edits the graph.
- Graph tools (`record_fact`, `report_finding`, `add_subgoal`, `complete_intent`,
  `prove_end`, `list_open_intents`, `abandon_intent`, `set_priority`, ...) are
  the only way to mutate state; per-phase permissions are enforced by the
  runner.
- `GenerateHTML` enables a live `graph.html` rewrite on every graph change. Set
  `Config.HTMLPath` to override the default `<WorkDir>/graph.html`, or register
  a custom `dag.Handler` via `Runner.AddHandler` to drive your own snapshots.
- See `examples/dag` for a runnable example.

## Skills and MCP

Use `skills.NewManager()`, then `AddDir` for a directory of skills or `AddSkill` for one `SKILL.md`. Pass the manager through `Config.Skills`.

MCP transports are available through `mcp.NewStdioTransport`, `mcp.NewHTTPTransport`, and `mcp.NewSSETransport`. Create a client with `mcp.NewClient`, call `Connect`, then pass it in `Config.Servers`. Tools use the name format `mcp__server__tool`. `Agent.Close` closes the configured clients.

## Example Command

`examples/claw` is a minimal example, not a full CLI. Change its endpoint, model, and task constants to try the SDK:

```sh
go run ./examples/claw
```

## Benchmark

`eval` runs outcome-based benchmarks without changing the agent loop. Every case gets a separate workspace, a new agent, and an independent validation command. The benchmark surface is split into two blocks:

- **性能块（确定性开销）**：`cmd/perf` 用确定性 provider 测 harness 本身的开销，不依赖模型或网络。
- **能力块（真实模型）**：`cmd/bench` 统一入口，按 `-suite` 跑 micro / swebench / tbench 三套能力基准，并采集真实 token、缓存命中率与恢复成本。

### 统一入口 `cmd/bench`

一个命令按需选择测试集：

```sh
go run ./cmd/bench -suite micro
go run ./cmd/bench -suite swebench -limit 1
go run ./cmd/bench -suite tbench
```

默认模型与端点为 `group/free` @ `http://127.0.0.1:3425/v1`，可用 `-model`、`-base-url`、`-api-key` 覆盖。`-suite micro` 是默认值，包含两道 Go-test-backed 用例（`config_edit`、`code_generation`），覆盖「改配置跑测试」和「读代码写表驱动测试」两类微能力；`-suite tbench` 只打印 Docker + Harbor 的接入步骤，不在此进程内编排容器。

The command streams a result after each case and writes a complete JSON report to `benchmark-results/`. Workspaces default to `benchmark-workspaces/`; passing `-keep=false` removes successful workspaces. Failed workspaces are always retained for inspection. A failed case does not stop the suite, but the command exits non-zero after writing the report.

Each result reports:

- Pass/fail, failure stage, validation output, and workspace path.
- Total, agent, and validation wall-clock durations, plus agent turns.
- Input, output, cache-read, cache-write, reasoning, and total tokens. `total` is input + output + cache-read + cache-write; reasoning is already part of output and is not added twice.
- 缓存命中率 = cache-read / (cache-read + cache-write)；缓存服务占比 = cache-read / (input + cache-read)。
- Calls, failures, and cumulative duration for every tool, plus aggregate tool calls.
- Provider retries, compactions, and turns/tokens/time spent recovering after the first tool failure.

The default fixtures are written in Go and validated with `go test`, so they work on Windows and Linux. Custom cases may use `ValidateCommand` as an argument vector, or `ValidateScript` with PowerShell on Windows and `sh` elsewhere. Token counts are reported exactly as supplied by the provider; no monetary cost is inferred without model pricing. Run a suite repeatedly before comparing prompt or engine changes because model behavior is probabilistic.

### 性能块（确定性开销）

Inspired by DeepSeek Harness's benchmark design, `cmd/perf` measures the production Harness loop with a deterministic provider and real local tools. No model or network service is used, so it isolates harness overhead from model latency:

```sh
go run ./cmd/perf
```

Each scenario runs in five fresh child processes with private temporary fixtures. The continuation case runs 800 real file reads through 100 model turns with a 100-turn preloaded history. The terminal case sends 1 MiB through the real bash tool. Reports retain every raw sample and calculate median, minimum, maximum, and P95 for wall time, peak process RSS, retained heap, and tool time. They also record the machine environment, workload, and timing boundaries.

These are diagnostic baselines, not universal cross-machine limits. Compare reports measured on the same idle machine and do not run builds or other benchmarks concurrently.

### 能力块：SWE-bench 补丁生成

`cmd/bench -suite swebench`（或独立入口 `cmd/swebench`）accepts official-style JSON or JSONL task data and generates an official-format predictions file while collecting per-task metrics:

```sh
go run ./cmd/swebench -data path/to/swe-bench-lite.json -instance sympy__sympy-20590
```

Without `-data`, it downloads and caches the first 100 SWE-bench Lite rows. `-limit 1` is the default; use `-limit 0` only when intending to run the entire downloaded set. Each task clones the public repository at `base_commit`, solves only from the supplied issue and local source, and exports `git diff` to `*.predictions.jsonl` after every task.

`generated` means a patch was produced, not that the issue was resolved. Official fail-to-pass/pass-to-pass grading requires the separate SWE-bench Docker harness:

```sh
python -m swebench.harness.run_evaluation --dataset_name princeton-nlp/SWE-bench_Lite --predictions_path benchmark-results/swebench-<run>.predictions.jsonl --max_workers 1 --run_id <new-run-id>
```

Use a fresh run ID when evaluating a different patch because official results are cached by run and instance ID.

To automate the grading step (requires Docker and `pip install swebench`), use the wrapper:

```sh
python cmd/swebench/evaluate.py --predictions benchmark-results/swebench-<run>.predictions.jsonl
```

### 能力块：Terminal-Bench 适配器

`examples/tbench` 提供 Harbor 自定义 agent 适配器，把预编译的 `tiny-agent` Linux 二进制上传进 Terminal-Bench 容器后跑 harness 循环。判分仍由官方 runner 完成：

```sh
GOOS=linux GOARCH=amd64 go build -o examples/tbench/bin/tiny-agent ./examples/tbench
harbor run -p path/to/task.toml -m openai/gpt-5 \
  --agent-import-path bench.harbor.tiny_harness_agent:TinyHarnessAgent
```

容器内默认经 `http://host.docker.internal:3425/v1` 访问宿主机模型端点；Linux 宿主需要 `--add-host host.docker.internal:host-gateway` 或改用宿主网关 IP。完整说明见 `examples/tbench/README.md`。

## Project Layout

```text
cmd/bench/      Unified benchmark CLI (micro / swebench / tbench)
cmd/swebench/   Dedicated SWE-bench patch generation CLI
cmd/perf/       Fresh-process deterministic performance measurements
examples/claw/  Minimal executable example
examples/dag/   Directed-graph run mode example
examples/tbench/ Terminal-Bench Harbor adapter and containerized agent CLI
eval/           Benchmark runner, metrics, and run helpers
harness/        Agent loop, events, history, and subagent orchestration
harness/goal/   Goal controller, judge, and audit store
harness/mcp/    MCP client and transports
harness/skills/ Skill discovery and loading
dag/            Directed-graph run mode, graph store, graph tools, HTML renderer
llm/            Provider interface and provider-neutral message types
llm/provider/   Model API implementations
tools/          Local, MCP, skill, and subagent tool adapters
compaction/     Compaction interface and built-in algorithms
internal/       Private transport and prompt assembly
```

## Development

```sh
go test ./...
go vet ./...
go build ./examples/claw
```
