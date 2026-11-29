package goal

import (
	"context"

	"github.com/boy-hack/tiny-go-harness/llm"
)

// Context carries everything a verifier needs to judge one candidate final
// answer. The harness fills History, FinalText, WorkDir, and Turns; the
// controller fills Objective and TokensUsed before invoking the judge.
type Context struct {
	Objective  *Objective
	FinalText  string
	History    []llm.Turn
	WorkDir    string
	Turns      int
	ToolsUsed  int
	TokensUsed int64
}

// TurnResult is the judge's verdict on one candidate answer. A deterministic
// verifier must decide Achieved; the model claiming success is not enough.
// FailureKey groups consecutive failures for the blocked threshold.
type TurnResult struct {
	Achieved   bool
	Evidence   string
	FailureKey string
}

// Judge deterministically evaluates whether an objective is achieved.
type Judge interface {
	Evaluate(ctx context.Context, in Context) (TurnResult, error)
}

// JudgeFunc adapts a plain function to the Judge interface.
type JudgeFunc func(ctx context.Context, in Context) (TurnResult, error)

func (f JudgeFunc) Evaluate(ctx context.Context, in Context) (TurnResult, error) {
	return f(ctx, in)
}
