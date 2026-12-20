package rsi

import "strings"

// Score is the scalar loss of one tape and the per-node residuals that feed credit assignment.
type Score struct {
	Total  float64
	Task   float64
	Struct float64
	Local  float64
	Cost   float64
	Nodes  []NodeScore
}

// NodeScore is the local loss of one node.
type NodeScore struct {
	ID       string
	Score    float64
	Class    string
	Residual string
}

// Loss computes L = Ltask + 0.5 Lstruct + 0.3 Llocal + 0.2 Lcost.
// A successful judge result has task loss 0. Otherwise a parsed go-test
// failure ratio is used when the judge text contains PASS and FAIL lines.
func Loss(t Tape) Score {
	task := taskLoss(t)
	structure := 0.0
	if t.MaxEmpty > 0 {
		ratio := float64(t.EmptyDecide) / float64(t.MaxEmpty)
		if ratio > 1 {
			ratio = 1
		}
		structure += ratio
	}
	if t.ProveOutsideReview {
		structure += 1
	}
	nodes := nodeScores(t)
	local := meanExecutable(t, nodes)
	cost := costLoss(t)
	return Score{
		Total:  task + 0.5*structure + 0.3*local + 0.2*cost,
		Task:   task,
		Struct: structure,
		Local:  local,
		Cost:   cost,
		Nodes:  nodes,
	}
}

func taskLoss(t Tape) float64 {
	if t.Success {
		return 0
	}
	if ratio, ok := judgeRatio(t.Judge); ok {
		return ratio
	}
	return 1
}

func judgeRatio(judge string) (float64, bool) {
	failed := strings.Count(judge, "--- FAIL:")
	passed := strings.Count(judge, "--- PASS:")
	if failed+passed == 0 {
		return 0, false
	}
	return float64(failed) / float64(failed+passed), true
}

func costLoss(t Tape) float64 {
	turn := 0.0
	if t.TurnBudget > 0 {
		turn = float64(t.Turns) / float64(t.TurnBudget)
		if turn > 1 {
			turn = 1
		}
	}
	fail := 0.0
	if t.ToolCalls > 0 {
		fail = float64(t.ToolFailed) / float64(t.ToolCalls)
		if fail > 1 {
			fail = 1
		}
	}
	return 0.5*turn + 0.5*fail
}

func nodeScores(t Tape) []NodeScore {
	scores := make([]NodeScore, len(t.Nodes))
	index := make(map[string]int, len(t.Nodes))
	for i, node := range t.Nodes {
		scores[i].ID = node.ID
		index[node.ID] = i
		if executable(node.Kind) {
			scores[i].Score, scores[i].Class, scores[i].Residual = executableScore(t, node)
		}
	}
	for _, node := range t.Nodes {
		if node.Kind != "fact" || !node.Contradicted {
			continue
		}
		for _, edge := range t.Edges {
			if edge.To != node.ID || (edge.Rel != "yields" && edge.Rel != "derived_from") {
				continue
			}
			src, ok := index[edge.From]
			if !ok {
				continue
			}
			from := t.Nodes[src]
			if !executable(from.Kind) || scores[src].Score >= 1 {
				continue
			}
			scores[src].Score = 1
			scores[src].Class = "contradicted_fact"
			scores[src].Residual = residual("contradicted_fact")
		}
	}
	return scores
}

func executableScore(t Tape, node Node) (float64, string, string) {
	switch {
	case node.Outside && (node.Exec == "failed" || node.State == "failed" || node.Falsifier):
		return 1, "tool_outside_workdir", residual("tool_outside_workdir")
	case node.Falsifier:
		return 1, "falsifier_hit", residual("falsifier_hit")
	case node.Exec == "failed" || node.State == "failed":
		return 1, "exec_failed", residual("exec_failed")
	case node.State == "done" && !hasRel(t, node.ID, "yields"):
		return 0.5, "done_without_evidence", residual("done_without_evidence")
	default:
		return 0, "", ""
	}
}

func meanExecutable(t Tape, scores []NodeScore) float64 {
	var sum float64
	var count int
	for i, node := range t.Nodes {
		if !executable(node.Kind) {
			continue
		}
		sum += scores[i].Score
		count++
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

func executable(kind string) bool {
	return kind == "bootstrap" || kind == "intent" || kind == "subgoal"
}

func hasRel(t Tape, id, rel string) bool {
	for _, edge := range t.Edges {
		if edge.From == id && edge.Rel == rel {
			return true
		}
	}
	return false
}

func residual(class string) string {
	switch class {
	case "tool_outside_workdir":
		return "exploring ran a tool outside WorkDir and the judge never ran"
	case "falsifier_hit":
		return "the falsifier held"
	case "exec_failed":
		return "the node execution failed"
	case "done_without_evidence":
		return "the node was marked done without a yielded fact or finding"
	case "prove_outside_review":
		return "prove_end ran outside the review beat"
	case "empty_decide":
		return "decide rounds produced no intent"
	case "contradicted_fact":
		return "a later exclusion contradicted a fact from this node"
	default:
		return class
	}
}
