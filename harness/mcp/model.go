package mcp

import (
	"context"
	"encoding/json"
)

// ModelTool is the executable tool shape from goai.Tool. It stays in this
// package so MCP tool conversion does not import the goai module.
type ModelTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	Execute     func(ctx context.Context, input json.RawMessage) (string, error)
}

// TokenSource provides authentication tokens for API requests.
// Implementations must be safe for concurrent use.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// InvalidatingTokenSource is a TokenSource whose cached token can be cleared.
type InvalidatingTokenSource interface {
	TokenSource
	Invalidate()
}

// StaticToken returns a TokenSource that always returns key.
func StaticToken(key string) TokenSource {
	return &staticToken{key: key}
}

type staticToken struct {
	key string
}

func (s *staticToken) Token(context.Context) (string, error) {
	return s.key, nil
}
