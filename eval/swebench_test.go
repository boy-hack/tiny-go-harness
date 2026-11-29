package eval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/llm"
)

func TestLoadAndSelectSWEInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "instances.jsonl")
	content := `{"instance_id":"owner__repo-1","repo":"owner/repo","base_commit":"abc","problem_statement":"first","patch":"hidden"}` + "\n" +
		`{"instance_id":"owner__repo-2","repo":"owner/repo","base_commit":"def","problem_statement":"second"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	instances, err := LoadSWEInstances(path)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := SelectSWEInstances(instances, "owner__repo-2", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0].ProblemStatement != "second" {
		t.Fatalf("selected = %#v", selected)
	}
	if _, err := SelectSWEInstances(instances, "missing", 0); err == nil {
		t.Fatal("missing instance was accepted")
	}
}

func TestFetchSWEDatasetCachesRows(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"rows":[{"row":{"instance_id":"owner__repo-1","repo":"owner/repo","base_commit":"abc","problem_statement":"issue"}}]}`))
	}))
	defer server.Close()
	cache := t.TempDir()
	path, err := FetchSWEDataset(context.Background(), server.Client(), server.URL, cache)
	if err != nil {
		t.Fatal(err)
	}
	instances, err := LoadSWEInstances(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(instances) != 1 || instances[0].InstanceID != "owner__repo-1" {
		t.Fatalf("instances = %#v", instances)
	}
}

func TestGenerateSWEPredictionAndMetrics(t *testing.T) {
	model := &scriptedProvider{messages: []llm.Message{
		toolCall("unknown", "{}"), textMessage("fixed", llm.Usage{Input: 3, Output: 2}),
	}}
	model.messages[0].Usage = llm.Usage{Input: 5, Output: 1}
	executor := &fakeSWEExecutor{patch: "diff --git a/a.go b/a.go\n"}
	runner := SWERunner{
		Model: "scripted", NewProvider: func() llm.Provider { return model },
		Options: SWEOptions{WorkRoot: t.TempDir(), Executor: executor},
	}
	predictionsPath := filepath.Join(t.TempDir(), "predictions.jsonl")
	report, err := runner.Generate(context.Background(), []SWEInstance{{
		InstanceID: "owner__repo-1", Repo: "owner/repo", BaseCommit: "abc", ProblemStatement: "issue",
	}}, predictionsPath)
	if err != nil {
		t.Fatal(err)
	}
	if report.Generated != 1 || report.Usage.Total != 11 || report.ToolFailures != 1 {
		t.Fatalf("report = %#v", report)
	}
	result := report.Results[0]
	if result.Recovery.Turns != 1 || result.Recovery.Tokens != 5 || result.PatchBytes == 0 {
		t.Fatalf("result = %#v", result)
	}
	if !strings.Contains(executor.promptDir, "owner__repo-1") {
		t.Fatalf("prepare directory = %q", executor.promptDir)
	}
	data, err := os.ReadFile(predictionsPath)
	if err != nil {
		t.Fatal(err)
	}
	var prediction SWEPrediction
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &prediction); err != nil {
		t.Fatal(err)
	}
	if prediction.ModelPatch != executor.patch || prediction.ModelNameOrPath != "scripted" || prediction.InstanceID != "owner__repo-1" {
		t.Fatalf("prediction = %#v", prediction)
	}
	if strings.Contains(model.requests[0].Messages[len(model.requests[0].Messages)-1].Text(), "patch") {
		t.Fatal("gold patch leaked into task prompt")
	}
}

type fakeSWEExecutor struct {
	promptDir string
	patch     string
}

func (f *fakeSWEExecutor) Prepare(_ context.Context, _ SWEInstance, workDir string) error {
	f.promptDir = workDir
	return os.MkdirAll(workDir, 0o755)
}

func (f *fakeSWEExecutor) Patch(context.Context, string) (string, error) {
	return f.patch, nil
}
