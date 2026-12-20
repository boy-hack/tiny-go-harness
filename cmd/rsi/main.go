// Command rsi runs the DAG benchmark suite through RSI generations.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/boy-hack/tiny-go-harness/eval"
	"github.com/boy-hack/tiny-go-harness/harness/dag"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/llm/provider"
	"github.com/boy-hack/tiny-go-harness/rsi"
)

func main() {
	modelFlag := flag.String("model", "group/free", "model name")
	baseFlag := flag.String("base-url", "http://127.0.0.1:3425", "OpenAI-compatible endpoint")
	apiKey := flag.String("api-key", eval.DefaultAPIKey, "API key")
	timeout := flag.Duration("timeout", 15*time.Minute, "per-attempt task timeout")
	epochs := flag.Int("epochs", 3, "maximum generations")
	dir := flag.String("dir", "", "training chart directory")
	flag.Parse()

	cases := eval.DAGSuite()
	byID := make(map[string]eval.TestCase, len(cases))
	tasks := make([]rsi.Task, 0, len(cases))
	for _, testCase := range cases {
		testCase.Timeout = *timeout
		byID[testCase.ID] = testCase
		tasks = append(tasks, rsi.Task{ID: testCase.ID})
		fmt.Printf("RSI_CASE %s %s\n", testCase.ID, testCase.Name)
	}
	model, baseURL, key := eval.ResolveEndpoint(*modelFlag, openAIBase(*baseFlag), *apiKey)
	if *dir == "" {
		*dir = "benchmark-results/rsi-" + time.Now().Format("20060102-150405")
	}
	fmt.Printf("RSI_MODEL %s %s\n", model, baseURL)
	fmt.Printf("RSI_DIR %s\n", *dir)
	fmt.Printf("RSI_EPOCHS %d\n", *epochs)
	os.Stdout.Sync()

	repo, err := rsi.OpenGit(".")
	if err != nil {
		fmt.Fprintf(os.Stderr, "RSI_FAIL git: %v\n", err)
		os.Exit(1)
	}
	loop := &rsi.Loop{
		Book:       rsi.DefaultBook(),
		Dev:        tasks,
		Delta:      0.05,
		MinSupport: 2,
		Git:        repo,
		Dir:        *dir,
		Generation: latestGeneration(),
		Forward: func(ctx context.Context, texts dag.RoleTexts, task rsi.Task) (rsi.Tape, error) {
			testCase, ok := byID[task.ID]
			if !ok {
				return rsi.Tape{}, fmt.Errorf("unknown case %s", task.ID)
			}
			fmt.Printf("RSI_FORWARD_START %s\n", task.ID)
			os.Stdout.Sync()
			execution := runCase(ctx, model, baseURL, key, testCase, texts)
			tape := toTape(task.ID, execution)
			score := rsi.Loss(tape)
			fmt.Printf("RSI_FORWARD_DONE %s passed=%t status=%s loss=%.3f outside=%t error=%s\n",
				task.ID, execution.Result.Passed, tape.Status, score.Total, execution.Outside, oneLine(execution.Result.Error))
			os.Stdout.Sync()
			return tape, nil
		},
	}
	for epoch := 1; epoch <= *epochs; epoch++ {
		fmt.Printf("RSI_EPOCH %d\n", epoch)
		os.Stdout.Sync()
		decision, err := loop.Epoch(context.Background())
		if err != nil {
			loop.Finish()
			fmt.Fprintf(os.Stderr, "RSI_FAIL %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("RSI_DECISION epoch=%d action=%s loss=%.3f branch=%s class=%s span=%s\n",
			epoch, decision.Action, decision.Loss, decision.Branch, decision.Gradient.Class, decision.Gradient.SpanID)
		os.Stdout.Sync()
		if decision.Action == rsi.ActionStop || decision.Action == rsi.ActionNone {
			break
		}
	}
	loop.Finish()
	fmt.Printf("RSI_CHART %s/train.html\n", *dir)
	fmt.Println("RSI_DONE")
}

func runCase(ctx context.Context, model, baseURL, apiKey string, testCase eval.TestCase, texts dag.RoleTexts) eval.DAGExecution {
	runner := eval.Runner{
		Model:       model,
		WorkRoot:    "benchmark-workspaces",
		KeepWorkDir: true,
		NewProvider: func() llm.Provider {
			return provider.NewOpenAIProvider(baseURL, apiKey, model)
		},
	}
	return runner.ExecuteDAG(ctx, testCase, texts)
}

func latestGeneration() int {
	out, err := exec.Command("git", "branch", "--list", "rsi/g*").Output()
	if err != nil {
		return 0
	}
	max := 0
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "*"))
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "rsi/g")
		if !ok || len(rest) < 3 {
			continue
		}
		n, err := strconv.Atoi(rest[:3])
		if err != nil {
			continue
		}
		if n > max {
			max = n
		}
	}
	return max
}

func toTape(id string, execution eval.DAGExecution) rsi.Tape {
	status := execution.End.Status
	if status == "" {
		if execution.End.Success {
			status = "done"
		} else {
			status = "error"
		}
	}
	tape := rsi.Tape{
		Task:       id,
		Status:     status,
		Success:    execution.End.Success,
		Judge:      execution.Judge,
		Turns:      execution.Result.Turns,
		TurnBudget: 40,
		ToolCalls:  execution.Result.ToolCalls,
		ToolFailed: execution.Result.ToolFailures,
	}
	for _, node := range execution.Nodes {
		item := rsi.Node{
			ID:     node.LocalID,
			Kind:   string(node.Kind),
			State:  node.State,
			Exec:   node.ExecState,
			Origin: node.Origin,
		}
		failed := node.ExecState == dag.ExecFailed || node.State == dag.StateFailed
		if execution.Outside && failed && (node.Kind == dag.KindBootstrap || node.Kind == dag.KindIntent) {
			item.Outside = true
		}
		tape.Nodes = append(tape.Nodes, item)
	}
	for _, edge := range execution.Edges {
		tape.Edges = append(tape.Edges, rsi.Edge{From: edge.Src, To: edge.Dst, Rel: string(edge.Rel)})
	}
	return tape
}

func openAIBase(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	if strings.HasSuffix(base, "/v1") {
		return base
	}
	return base + "/v1"
}

func oneLine(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 180 {
		return text[:180]
	}
	return text
}
