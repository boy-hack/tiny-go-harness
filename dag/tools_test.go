package dag

import (
	"context"
	"encoding/json"
	"testing"
)

func call(t *testing.T, tool tool, args map[string]any) (string, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return tool.Execute(context.Background(), raw)
}

type tool interface {
	Execute(ctx context.Context, args json.RawMessage) (string, error)
}

func TestExecuteCannotAddSubGoal(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	SeedEnd(s, "e")
	boot := SeedBootstrap(s, begin.LocalID)
	list, ctx := NewGraphTools(s)
	ctx.setPolicy(false, false, true, boot.LocalID)
	var addSubGoal, proveEnd, recordFact tool
	for _, base := range list {
		switch base.Name() {
		case "add_subgoal":
			addSubGoal = base
		case "prove_end":
			proveEnd = base
		case "record_fact":
			recordFact = base
		}
	}
	if _, err := call(t, addSubGoal, map[string]any{"summary": "x", "intent_id": begin.LocalID}); err == nil {
		t.Fatal("execute phase must not add_subgoal")
	}
	if _, err := call(t, proveEnd, map[string]any{"intent_id": "n0"}); err == nil {
		t.Fatal("prove_end with non-finding must fail")
	}
	if _, err := call(t, recordFact, map[string]any{"summary": "f", "intent_id": boot.LocalID}); err != nil {
		t.Fatalf("record_fact should work: %v", err)
	}
}

func TestProveEndRequiresFinding(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	SeedEnd(s, "e")
	boot := SeedBootstrap(s, begin.LocalID)
	list, ctx := NewGraphTools(s)
	ctx.setPolicy(true, true, true, boot.LocalID)
	var proveEnd tool
	for _, base := range list {
		if base.Name() == "prove_end" {
			proveEnd = base
		}
	}
	if _, err := call(t, proveEnd, map[string]any{"intent_id": begin.LocalID}); err == nil {
		t.Fatal("prove_end must reject non-finding")
	}
}

func TestProveEndJudgeGate(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	SeedEnd(s, "e")
	boot := SeedBootstrap(s, begin.LocalID)
	finding := s.AddFinding(FindingData{Summary: "solved", Evidence: "repro"}, boot.LocalID)

	list, ctx := NewGraphTools(s)
	ctx.setPolicy(true, true, true, boot.LocalID)
	var proveEnd tool
	for _, base := range list {
		if base.Name() == "prove_end" {
			proveEnd = base
		}
	}

	ctx.setVerify(JudgeFunc(func(context.Context, ProveContext) (bool, string, error) {
		return false, "tests failing", nil
	}), "g", "e", t.TempDir())
	if _, err := call(t, proveEnd, map[string]any{"intent_id": finding.LocalID}); err == nil {
		t.Fatal("prove_end must fail when judge rejects")
	}
	if s.EndDone() {
		t.Fatal("end must not be done after judge rejection")
	}

	ctx.setVerify(JudgeFunc(func(context.Context, ProveContext) (bool, string, error) {
		return true, "tests pass", nil
	}), "g", "e", t.TempDir())
	if _, err := call(t, proveEnd, map[string]any{"intent_id": finding.LocalID}); err != nil {
		t.Fatalf("prove_end should pass: %v", err)
	}
	if !s.EndDone() {
		t.Fatal("end must be done after judge acceptance")
	}
}

func TestAddSubGoalAcceptsSemanticParentNames(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	SeedEnd(s, "e")
	boot := SeedBootstrap(s, begin.LocalID)
	list, ctx := NewGraphTools(s)
	ctx.setPolicy(true, false, true, boot.LocalID)
	var addSubGoal tool
	for _, base := range list {
		if base.Name() == "add_subgoal" {
			addSubGoal = base
		}
	}
	if addSubGoal == nil {
		t.Fatal("add_subgoal tool missing")
	}
	for _, parent := range []string{"begin", "bootstrap", "boot"} {
		if _, err := call(t, addSubGoal, map[string]any{"summary": "s", "intent_id": parent}); err != nil {
			t.Fatalf("add_subgoal with parent %q should resolve: %v", parent, err)
		}
	}
	if _, err := call(t, addSubGoal, map[string]any{"summary": "s", "intent_id": "end"}); err == nil {
		t.Fatal("add_subgoal with end parent must be rejected")
	}
}
