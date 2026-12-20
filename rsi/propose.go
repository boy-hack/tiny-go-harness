package rsi

import "context"

// Proposer turns one gradient into a single patch.
type Proposer interface {
	Propose(ctx context.Context, book Book, grad Gradient) (Patch, error)
}

// RuleProposer writes a fixed sentence for error classes the loss can name.
// Unknown classes return ErrNoUpdate.
type RuleProposer struct{}

// Propose implements Proposer.
func (RuleProposer) Propose(_ context.Context, _ Book, grad Gradient) (Patch, error) {
	switch grad.Class {
	case "tool_outside_workdir":
		return Patch{
			SpanID: grad.SpanID,
			Op:     "add",
			Text:   "Run tests and shell commands only in WorkDir. After the first passing test, stop probing and wait for the concluding beat.",
		}, nil
	case "prove_outside_review":
		return Patch{
			SpanID: grad.SpanID,
			Op:     "add",
			Text:   "Call request_review before prove_end. prove_end runs only in the review beat.",
		}, nil
	case "done_without_evidence":
		return Patch{
			SpanID: grad.SpanID,
			Op:     "add",
			Text:   "Do not mark work done unless a fact or finding was recorded and yielded from this node.",
		}, nil
	case "empty_decide":
		return Patch{
			SpanID: "decide.job",
			Op:     "add",
			Text:   "When no hypothesis is worth testing, answer none instead of stopping with an empty decision.",
		}, nil
	default:
		return Patch{}, ErrNoUpdate
	}
}
