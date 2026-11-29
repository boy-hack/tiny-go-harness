package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/boy-hack/tiny-go-harness/harness/mcp"
)

type McpTool struct{ Tool mcp.ModelTool }

func (t McpTool) Name() string { return t.Tool.Name }

func (t McpTool) Definition() Tool {
	params := ObjectSchema(nil, nil)
	if json.Valid(t.Tool.InputSchema) && len(t.Tool.InputSchema) > 0 && string(t.Tool.InputSchema) != "null" {
		params = Schema{Raw: append(json.RawMessage(nil), t.Tool.InputSchema...)}
	}
	return Tool{Name: t.Tool.Name, Description: t.Tool.Description, Parameters: params}
}

func (t McpTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if t.Tool.Execute == nil {
		return "", fmt.Errorf("mcp tool %s cannot be executed", t.Tool.Name)
	}
	return t.Tool.Execute(ctx, args)
}
