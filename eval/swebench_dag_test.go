package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndSelectSWEDAGInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "instances.json")
	content := `[
		{"instance_id":"owner__repo-1","repo":"owner/repo","base_commit":"abc","problem_statement":"first","FAIL_TO_PASS":["test_one"],"test_patch":"hidden"},
		{"instance_id":"owner__repo-2","repo":"owner/repo","base_commit":"def","problem_statement":"second","PASS_TO_PASS":["test_keep"]}
	]`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	instances, err := LoadSWEDAGInstances(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(instances) != 2 {
		t.Fatalf("len(instances) = %d, want 2", len(instances))
	}
	selected, err := SelectSWEDAGInstances(instances, "owner__repo-2", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(selected) != 1 || selected[0].ProblemStatement != "second" {
		t.Fatalf("selected = %#v", selected)
	}
	var raw map[string]any
	if err := json.Unmarshal(selected[0].Raw, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["PASS_TO_PASS"]; !ok {
		t.Fatalf("raw row lost PASS_TO_PASS: %s", selected[0].Raw)
	}
	if _, err := SelectSWEDAGInstances(instances, "missing", 0); err == nil {
		t.Fatal("missing instance was accepted")
	}
}
