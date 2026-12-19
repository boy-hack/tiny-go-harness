package dag

import (
	"strings"
)

const (
	// MaxNewIntentsPerRound is the soft cap for intents proposed at once.
	MaxNewIntentsPerRound = 3
	// MaxOpenChildrenPerParent caps fan-out under one parent.
	MaxOpenChildrenPerParent = 3
	// MaxTotalIntentsDefault caps executable nodes before planning is skipped.
	MaxTotalIntentsDefault = 40
)

// SeedBegin creates the start node, which doubles as the goal.
func SeedBegin(store *Store, goal string) *Node {
	g := strings.TrimSpace(goal)
	if g == "" {
		g = "(unspecified goal)"
	}
	return store.AddNode(KindBegin, StateDone, "system", g, g, 10)
}

// SeedEnd creates the end node if absent.
func SeedEnd(store *Store, expectedResult string) *Node {
	if end := store.GetEndNode(); end != nil {
		return end
	}
	hint := strings.TrimSpace(expectedResult)
	if hint == "" {
		hint = "end"
	}
	return store.AddNode(KindEnd, StateOpen, "system", "end", hint, 5)
}

// SeedBootstrap creates the first claimable node under begin.
func SeedBootstrap(store *Store, beginID string) *Node {
	for _, n := range store.GetByKind(KindBootstrap) {
		return n
	}
	summary := "Initial investigation"
	detail := "Start working immediately. During exploring, call record_fact as soon as an observation is confirmed and report findings as soon as they are real. Do not write intents. " +
		"The concluding beat summarizes those facts, then writes 1 to 3 intents. Do not call complete_intent; the runner closes bootstrap. " +
		"Call request_review when the goal is met. prove_end is only available in the review beat."
	return store.AddBootstrap(summary, detail, beginID, 10)
}

// RankAndCapIntents ranks intents by priority, caps to maxN, and forces one
// high-priority lead with the rest low priority.
func RankAndCapIntents(intents []IntentData, maxN int) []IntentData {
	out := rankIntents(intents)
	if maxN <= 0 {
		maxN = MaxNewIntentsPerRound
	}
	if len(out) > maxN {
		out = out[:maxN]
	}
	return enforceOneHighRestLow(out)
}

func rankIntents(intents []IntentData) []IntentData {
	if len(intents) == 0 {
		return nil
	}
	out := make([]IntentData, len(intents))
	copy(out, intents)
	for i := range out {
		if out[i].Priority <= 0 {
			p := 10 - i
			if p < 1 {
				p = 1
			}
			out[i].Priority = p
		}
	}
	sortIntents(out)
	return out
}

func sortIntents(intents []IntentData) {
	for i := 1; i < len(intents); i++ {
		for j := i; j > 0; j-- {
			if intents[j].Priority > intents[j-1].Priority {
				intents[j], intents[j-1] = intents[j-1], intents[j]
				continue
			}
			break
		}
	}
}

func enforceOneHighRestLow(intents []IntentData) []IntentData {
	if len(intents) == 0 {
		return intents
	}
	const high, low = 10, 2
	intents[0].Priority = high
	for i := 1; i < len(intents); i++ {
		intents[i].Priority = low
	}
	return intents
}

// ApplySpawnedIntents writes intents under the first source node with a
// recorded origin, enforcing dedup and fan-out caps.
func ApplySpawnedIntents(store *Store, intents []IntentData, sourceNodes []*Node, origin string) []*Node {
	if len(intents) == 0 || len(sourceNodes) == 0 || sourceNodes[0] == nil {
		return nil
	}
	if strings.TrimSpace(origin) == "" {
		origin = "executor"
	}
	parent := sourceNodes[0]
	intents = RankAndCapIntents(intents, MaxNewIntentsPerRound)
	var created []*Node
	for _, intent := range intents {
		if len(created) >= MaxNewIntentsPerRound {
			break
		}
		if store.HasSimilarIntent(intent.Summary) {
			continue
		}
		if store.CountOpenChildren(parent.LocalID) >= MaxOpenChildrenPerParent {
			break
		}
		priority := intent.Priority
		if priority <= 0 {
			priority = 2
		}
		if len(created) >= 1 && priority > 3 {
			priority = 2
		}
		if len(created) == 0 {
			priority = 10
		}
		acceptance := strings.TrimSpace(intent.Acceptance)
		if acceptance == "" {
			acceptance = strings.TrimSpace(intent.Rationale)
		}
		if acceptance == "" {
			acceptance = "the observation named in the hypothesis holds"
		}
		falsifier := strings.TrimSpace(intent.Falsifier)
		if falsifier == "" {
			falsifier = "the observation named in the hypothesis does not hold"
		}
		node, err := store.AddIntentWithOpts(intent.Summary, parent.LocalID, origin, IntentOpts{
			Acceptance: acceptance,
			Falsifier:  falsifier,
			Priority:   priority,
			Note:       intent.Note,
			BasedOn:    intent.BasedOn,
		})
		if err != nil {
			continue
		}
		created = append(created, node)
	}
	return created
}

// FinalizeSuccess marks the end node done and prunes open work.
func FinalizeSuccess(store *Store, reason string) int {
	if end := store.GetEndNode(); end != nil && end.State != StateDone {
		store.MarkEndDone()
	}
	if reason == "" {
		reason = "goal achieved; remaining open intents skipped"
	}
	return store.SkipOpenIntents(reason)
}

// ShouldSkipPlan reports whether the executable node budget is exhausted.
func ShouldSkipPlan(store *Store) bool {
	return store.CountIntents() >= MaxTotalIntentsDefault
}

// AddProvesEdges adds proves edges from sources to dst, never back to begin.
func AddProvesEdges(store *Store, sources []*Node, dst *Node) {
	if dst == nil || dst.Kind == KindBegin {
		return
	}
	for _, src := range sources {
		if src == nil || src.LocalID == dst.LocalID {
			continue
		}
		store.AddEdge(src.LocalID, dst.LocalID, RelProves)
	}
}
