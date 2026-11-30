package dag

import "context"

// ProveContext carries everything a verifier needs to judge a prove_end claim.
type ProveContext struct {
	Goal            string
	Expected        string
	WorkDir         string
	FindingSummary  string
	FindingEvidence string
	GraphSummary    string
}

// Judge deterministically verifies a prove_end claim. The model asserting
// success is not enough; the judge decides whether the end node may be proved.
// A nil judge trusts the model.
type Judge interface {
	Prove(ctx context.Context, in ProveContext) (bool, string, error)
}

// JudgeFunc adapts a plain function to Judge.
type JudgeFunc func(ctx context.Context, in ProveContext) (bool, string, error)

// Prove implements Judge.
func (f JudgeFunc) Prove(ctx context.Context, in ProveContext) (bool, string, error) {
	return f(ctx, in)
}
