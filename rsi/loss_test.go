package rsi

import "testing"

func TestLossKeepsFactsAtZeroAndScoresOutsideTimeout(t *testing.T) {
	score := Loss(failOutside("calc"))
	if score.Task != 1 {
		t.Fatalf("task loss = %v, want 1", score.Task)
	}
	if score.Local != 1 {
		t.Fatalf("local loss = %v, want 1", score.Local)
	}
	for _, node := range score.Nodes {
		if node.ID == "f1" && node.Score != 0 {
			t.Fatalf("fact score = %v, want 0", node.Score)
		}
	}
	const want = 1.375
	if diff := score.Total - want; diff < -0.0001 || diff > 0.0001 {
		t.Fatalf("total = %v, want %v", score.Total, want)
	}
}

func TestLossUsesJudgeFailureRatio(t *testing.T) {
	tape := passTape("t")
	tape.Success = false
	tape.Judge = "--- PASS: TestA\n--- FAIL: TestB\n--- FAIL: TestC\n"
	score := Loss(tape)
	const want = 2.0 / 3.0
	if diff := score.Task - want; diff < -0.0001 || diff > 0.0001 {
		t.Fatalf("task loss = %v, want %v", score.Task, want)
	}
}

func TestLossAddsProveOutsideReview(t *testing.T) {
	tape := passTape("t")
	tape.Success = false
	tape.ProveOutsideReview = true
	score := Loss(tape)
	if score.Struct < 1 {
		t.Fatalf("struct loss = %v, want at least 1", score.Struct)
	}
}
