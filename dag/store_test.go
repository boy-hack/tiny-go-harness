package dag

import "testing"

func ids(nodes []*Node) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.LocalID)
	}
	return out
}

func TestSeedAndClaimBootstrapExclusive(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "goal")
	SeedEnd(s, "expected")
	boot := SeedBootstrap(s, begin.LocalID)
	sg, err := s.AddSubGoal("locate entrypoint", "", boot.LocalID, "bootstrap", 10)
	if err != nil {
		t.Fatal(err)
	}
	claimed := s.ClaimIndependent(2)
	if len(claimed) != 1 || claimed[0].LocalID != boot.LocalID {
		t.Fatalf("want exclusive bootstrap, got %v", ids(claimed))
	}
	if sg.State != StateOpen {
		t.Fatalf("subgoal should wait while bootstrap runs, state=%s", sg.State)
	}
	s.ConcludeIntent(boot.LocalID, StateDone, "handoff")
	next := s.ClaimIntent()
	if next == nil || next.LocalID != sg.LocalID {
		t.Fatalf("after bootstrap, want subgoal, got %+v", next)
	}
}

func TestIntentNotClaimable(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	sg, err := s.AddSubGoal("step", "", begin.LocalID, "decide", 10)
	if err != nil {
		t.Fatal(err)
	}
	s.AddIntent("try default creds", "", sg.LocalID, "execute", 2)
	open := s.ListOpenIntents()
	if len(open) != 1 || open[0].LocalID != sg.LocalID {
		t.Fatalf("intent must not be claimable, open=%v", ids(open))
	}
}

func TestProveEndFinalizes(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "goal")
	SeedEnd(s, "expected")
	boot := SeedBootstrap(s, begin.LocalID)
	s.ConcludeIntent(boot.LocalID, StateDone, "")
	finding := s.AddFinding(FindingData{Summary: "flag", Evidence: "repro"}, boot.LocalID)
	AddProvesEdges(s, []*Node{finding}, s.GetEndNode())
	FinalizeSuccess(s, "done")
	if !s.EndDone() {
		t.Fatal("end should be done")
	}
	if got := s.ListOpenIntents(); len(got) != 0 {
		t.Fatalf("open intents should be pruned, got %v", ids(got))
	}
}

func TestFactDedupByKey(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "g")
	sg, _ := s.AddSubGoal("step", "", begin.LocalID, "decide", 10)
	s.AddFactData(FactData{Summary: "config", Category: FactObservation, Target: "config.json"}, sg.LocalID)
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
