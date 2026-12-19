package dag

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func ids(nodes []*Node) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.LocalID)
	}
	return out
}

func addIntent(t *testing.T, s *Store, detail, parent string, priority int) *Node {
	t.Helper()
	n, err := s.AddIntentWithOpts(detail, parent, "decide", IntentOpts{
		Acceptance: "the check passes",
		Falsifier:  "the check fails",
		Priority:   priority,
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPausedIntentIsNotReadyUntilResume(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "goal")
	boot := SeedBootstrap(s, begin.LocalID)
	if err := s.MarkRunning(boot.LocalID); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteBootstrap(boot.LocalID); err != nil {
		t.Fatal(err)
	}
	intent := addIntent(t, s, "check the parser", begin.LocalID, 4)
	if err := s.MarkRunning(intent.LocalID); err != nil {
		t.Fatal(err)
	}
	if err := s.ConcludeIntentChecked(intent.LocalID, ExecPaused, "need the schema file"); err != nil {
		t.Fatal(err)
	}
	if ready := s.ListReadyIntents(); len(ready) != 0 {
		t.Fatalf("paused intent must not be ready, got %v", ids(ready))
	}
	if intent.Priority != 4 || intent.Depth != 1 {
		t.Fatalf("priority/depth changed: p=%d d=%d", intent.Priority, intent.Depth)
	}
	if err := s.ResumeIntent(intent.LocalID, "schema file is now in the tree"); err != nil {
		t.Fatal(err)
	}
	ready := s.ListReadyIntents()
	if len(ready) != 1 || ready[0].LocalID != intent.LocalID {
		t.Fatalf("resume should return the same intent, got %v", ids(ready))
	}
	if ready[0].Priority != 4 || ready[0].Depth != 1 {
		t.Fatalf("resume changed priority/depth: p=%d d=%d", ready[0].Priority, ready[0].Depth)
	}
}

func TestReadyIntentsOrderByPriorityThenDepth(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "goal")
	_ = SeedBootstrap(s, begin.LocalID)
	low := addIntent(t, s, "low priority", begin.LocalID, 2)
	highDeepParent := addIntent(t, s, "parent", begin.LocalID, 9)
	child := addIntent(t, s, "deeper child", highDeepParent.LocalID, 9)
	high := addIntent(t, s, "same depth higher", begin.LocalID, 9)
	ready := s.ListReadyIntents()
	got := ids(ready)
	if len(got) != 4 {
		t.Fatal(got)
	}
	if got[0] == low.LocalID || got[0] == child.LocalID {
		t.Fatalf("shallow priority 9 should lead, got %v", got)
	}
	if got[len(got)-1] != low.LocalID {
		t.Fatalf("priority 2 should be last, got %v", got)
	}
	if child.Depth != 2 || high.Depth != 1 {
		t.Fatalf("depth parent=%d child=%d", high.Depth, child.Depth)
	}
}

func TestConcludeIntentRequiresDetail(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "goal")
	intent := addIntent(t, s, "check", begin.LocalID, 3)
	if err := s.MarkRunning(intent.LocalID); err != nil {
		t.Fatal(err)
	}
	if err := s.ConcludeIntentChecked(intent.LocalID, StateDone, "  "); err == nil {
		t.Fatal("empty detail must be rejected")
	}
}

func TestBootstrapCompletesWithEmptyDetail(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "goal")
	boot := SeedBootstrap(s, begin.LocalID)
	if err := s.MarkRunning(boot.LocalID); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteBootstrap(boot.LocalID); err != nil {
		t.Fatal(err)
	}
	if boot.State != StateDone || boot.ExecState != ExecDone {
		t.Fatalf("bootstrap=%s/%s", boot.State, boot.ExecState)
	}
}

func TestRunningNormalizesToExecFailedOnLoad(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "goal")
	intent := addIntent(t, s, "check", begin.LocalID, 5)
	dir := t.TempDir()
	s.SetWorkDir(dir)
	if err := s.MarkRunning(intent.LocalID); err != nil {
		t.Fatal(err)
	}
	loaded := NewStore()
	if err := loaded.LoadYAML(dir); err != nil {
		t.Fatal(err)
	}
	got := loaded.GetNode(intent.LocalID)
	if got == nil || got.ExecState != ExecFailed || got.State != StateOpen {
		t.Fatalf("loaded=%+v", got)
	}
	text, err := os.ReadFile(filepath.Join(dir, GraphMarkdownFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), "Acceptance:") {
		t.Fatalf("board missing acceptance:\n%s", text)
	}
}

func TestBasedOnRejectsNonFacts(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "goal")
	finding := s.AddFinding(FindingData{Summary: "saw", Evidence: "log"}, begin.LocalID)
	_, err := s.AddIntentWithOpts("guess", begin.LocalID, "decide", IntentOpts{
		Acceptance: "yes", Falsifier: "no", Priority: 5, BasedOn: []string{finding.LocalID},
	})
	if err == nil {
		t.Fatal("based_on must reject a finding")
	}
}

func TestProveEndFinalizes(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "goal")
	SeedEnd(s, "expected")
	boot := SeedBootstrap(s, begin.LocalID)
	if err := s.CompleteBootstrap(boot.LocalID); err != nil {
		t.Fatal(err)
	}
	finding := s.AddFinding(FindingData{Summary: "flag", Evidence: "repro"}, boot.LocalID)
	AddProvesEdges(s, []*Node{finding}, s.GetEndNode())
	FinalizeSuccess(s, "done")
	if !s.EndDone() {
		t.Fatal("end should be done")
	}
	if got := s.ListReadyIntents(); len(got) != 0 {
		t.Fatalf("open intents should be pruned, got %v", ids(got))
	}
}

func TestFactDedupByKey(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	intent := addIntent(t, s, "step", begin.LocalID, 10)
	s.AddFactData(FactData{Summary: "config", Category: FactObservation, Target: "config.json"}, intent.LocalID)
	if !s.HasDuplicateFact(FactData{Summary: "other", Category: FactObservation, Target: "config.json"}) {
		t.Fatal("same category:target should dedup")
	}
}

func TestChangeNotification(t *testing.T) {
	s := NewStore()
	var n int
	s.SetOnChange(func() { n++ })
	SeedBegin(s, "g")
	SeedEnd(s, "e")
	SeedBootstrap(s, "x")
	if n == 0 {
		t.Fatal("expected change notifications")
	}
}
