package llm

import (
	"context"
	"iter"
)

type Provider interface {
	ID() string
	SupportsImage() bool
	ModelLimits() (maxOutput, contextWindow int)
	Stream(ctx context.Context, req Request) iter.Seq2[Event, error]
	Complete(ctx context.Context, req Request) (Message, error)
}
