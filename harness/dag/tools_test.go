package dag

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/boy-hack/tiny-go-harness/tools"
)

func call(t *testing.T, tool tool, args map[string]any) (string, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return tool.Execute(context.Background(), raw)
}

type tool interface {
	Name() string
	Execute(ctx context.Context, args json.RawMessage) (string, error)
}

func toolByName(list []tools.BaseTool, name string) tool {
	for _, base := range list {
		if base.Name() == name {
			return base
		}
	}
	return nil
}

func TestExploringRecordsFacts(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	SeedEnd(s, "e")
	boot := SeedBootstrap(s, begin.LocalID)
	list, ctx := NewGraphTools(s)
	ctx.setSession(RoleExecute, SessionExploring, boot.LocalID)
	record := toolByName(list, "record_fact")
	addIntent := toolByName(list, "add_intent")
	report := toolByName(list, "report_finding")
	merge := toolByName(list, "merge_facts")
	if _, err := call(t, record, map[string]any{"summary": "parser accepts integers"}); err != nil {
		t.Fatalf("exploring should record a fact: %v", err)
	}
	if _, err := call(t, addIntent, map[string]any{"detail": "d", "acceptance": "a", "falsifier": "f", "priority": 5}); err == nil {
		t.Fatal("execute must reject add_intent")
	}
	if _, err := call(t, report, map[string]any{"summary": "solved", "evidence": "repro"}); err != nil {
		t.Fatalf("report_finding should work while exploring: %v", err)
	}
	if _, err := call(t, merge, map[string]any{"ids": []string{"n1", "n2"}, "detail": "merged"}); err == nil {
		t.Fatal("exploring must leave merge_facts for the concluding beat")
	}
	ctx.setSession(RoleDecide, SessionDecide, "")
	if _, err := call(t, record, map[string]any{"summary": "later"}); err == nil {
		t.Fatal("Decide must reject record_fact")
	}
}

func TestConcludingWritesFactAndClosesIntent(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	intent := addIntent(t, s, "check", begin.LocalID, 6)
	if err := s.MarkRunning(intent.LocalID); err != nil {
		t.Fatal(err)
	}
	list, ctx := NewGraphTools(s)
	ctx.setSession(RoleExecute, SessionConcluding, intent.LocalID)
	record := toolByName(list, "record_fact")
	complete := toolByName(list, "complete_intent")
	if _, err := call(t, record, map[string]any{"summary": "parser accepts integers"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(t, record, map[string]any{"summary": "parser accepts negative integers"}); err != nil {
		t.Fatal(err)
	}
	facts := s.GetByKind(KindFact)
	if len(facts) != 2 {
		t.Fatalf("facts=%d", len(facts))
	}
	merge := toolByName(list, "merge_facts")
	if _, err := call(t, merge, map[string]any{"ids": []string{facts[0].LocalID, facts[1].LocalID}, "detail": "parser accepts integers, including negatives"}); err != nil {
		t.Fatalf("concluding should merge facts: %v", err)
	}
	if _, err := call(t, complete, map[string]any{"state": "done", "detail": "integers parse"}); err != nil {
		t.Fatal(err)
	}
	if intent.State != StateDone || intent.ExecState != ExecDone {
		t.Fatalf("intent=%s/%s", intent.State, intent.ExecState)
	}
}

func TestProveEndOnlyInReview(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	SeedEnd(s, "e")
	boot := SeedBootstrap(s, begin.LocalID)
	s.AddFinding(FindingData{Summary: "solved", Evidence: "repro"}, boot.LocalID)
	list, ctx := NewGraphTools(s)
	ctx.setSession(RoleExecute, SessionExploring, boot.LocalID)
	prove := toolByName(list, "prove_end")
	if _, err := call(t, prove, map[string]any{"reason": "done"}); err == nil {
		t.Fatal("prove_end must wait for the review beat")
	}
	ctx.setSession(RoleExecute, SessionReviewing, boot.LocalID)
	if _, err := call(t, prove, map[string]any{}); err == nil {
		t.Fatal("prove_end requires reason")
	}
}

func TestProveEndJudgeGate(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	SeedEnd(s, "e")
	boot := SeedBootstrap(s, begin.LocalID)
	s.AddFinding(FindingData{Summary: "solved", Evidence: "repro"}, boot.LocalID)
	list, ctx := NewGraphTools(s)
	ctx.setSession(RoleExecute, SessionReviewing, boot.LocalID)
	prove := toolByName(list, "prove_end")
	ctx.setVerify(JudgeFunc(func(context.Context, ProveContext) (bool, string, error) {
		return false, "tests failing", nil
	}), "g", "e", t.TempDir())
	if _, err := call(t, prove, map[string]any{"reason": "tests pass"}); err == nil {
		t.Fatal("prove_end must fail when judge rejects")
	}
	if s.EndDone() {
		t.Fatal("end must not be done after judge rejection")
	}
	ctx.setVerify(JudgeFunc(func(_ context.Context, in ProveContext) (bool, string, error) {
		if in.FindingEvidence != "repro" {
			return false, "missing evidence", nil
		}
		return true, "tests pass", nil
	}), "g", "e", t.TempDir())
	if _, err := call(t, prove, map[string]any{"reason": "tests pass"}); err != nil {
		t.Fatalf("prove_end should pass: %v", err)
	}
	if !s.EndDone() {
		t.Fatal("end must be done after judge acceptance")
	}
}

func TestAddIntentAcceptsSemanticParents(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	SeedEnd(s, "e")
	boot := SeedBootstrap(s, begin.LocalID)
	list, ctx := NewGraphTools(s)
	ctx.setSession(RoleBootstrap, SessionConcluding, boot.LocalID)
	add := toolByName(list, "add_intent")
	sub := toolByName(list, "add_subgoal")
	if _, err := call(t, sub, map[string]any{"summary": "s"}); err == nil {
		t.Fatal("add_subgoal must direct the caller to add_intent")
	}
	for _, parent := range []string{"begin", "bootstrap", "boot"} {
		priority := 5
		if _, err := call(t, add, map[string]any{
			"detail": "try the next file", "acceptance": "file loads", "falsifier": "file missing",
			"priority": priority, "parent_id": parent,
		}); err != nil {
			t.Fatalf("add_intent parent %q: %v", parent, err)
		}
	}
	if _, err := call(t, add, map[string]any{
		"detail": "bad", "acceptance": "a", "falsifier": "f", "priority": 1, "parent_id": "end",
	}); err == nil {
		t.Fatal("end cannot parent an intent")
	}
}

func TestBasedOnToolRejectsFinding(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	boot := SeedBootstrap(s, begin.LocalID)
	finding := s.AddFinding(FindingData{Summary: "x", Evidence: "y"}, boot.LocalID)
	list, ctx := NewGraphTools(s)
	ctx.setSession(RoleDecide, SessionDecide, "")
	add := toolByName(list, "add_intent")
	if _, err := call(t, add, map[string]any{
		"detail": "guess", "acceptance": "a", "falsifier": "f", "priority": 4,
		"parent_id": begin.LocalID, "based_on": []string{finding.LocalID},
	}); err == nil {
		t.Fatal("based_on must reject a finding")
	}
}
