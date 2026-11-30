package tools

import (
	"context"
	"encoding/json"
	"fmt"
)

// BaseTool combines the model-facing definition with its local implementation.
type BaseTool interface {
	Name() string
	Definition() Tool
	Execute(ctx context.Context, args json.RawMessage) (string, error)
}

// Registry stores tools and dispatches model tool calls by name.
type Registry interface {

	// GetAvailableTools returns definitions in registration order.
	GetAvailableTools() []Tool

	// Execute runs a tool and always returns a model-readable result.
	Execute(ctx context.Context, call ToolCall) ToolResult

	Get(name string) (BaseTool, bool)

	Register(tool BaseTool)
}
type registryImpl struct {
	order []string
	tools map[string]BaseTool
}

func NewRegistry(local ...BaseTool) Registry {
	registry := &registryImpl{tools: make(map[string]BaseTool)}
	for _, tool := range local {
		registry.Register(tool)
	}
	return registry
}

func (r *registryImpl) Register(tool BaseTool) {
	name := tool.Name()
	if _, ok := r.tools[name]; ok {
		return
	}
	r.tools[name] = tool
	r.order = append(r.order, name)
}
func (r *registryImpl) GetAvailableTools() []Tool {
	tools := make([]Tool, 0, len(r.order))
	for _, name := range r.order {
		tools = append(tools, r.tools[name].Definition())
	}
	return tools
}
func (r *registryImpl) Get(name string) (BaseTool, bool) {
	tool, ok := r.tools[name]
	return tool, ok
}
func (r *registryImpl) Execute(ctx context.Context, call ToolCall) ToolResult {
	tool, ok := r.tools[call.Name]
	if !ok {
		err := fmt.Sprintf("Tool %s not registered", call.Name)
		return ToolResult{
			ToolCallID: call.ID,
			Output:     err,
			IsError:    true}
	}
	if call.ArgumentsError != "" {
		return ToolResult{
			ToolCallID: call.ID,
			Output:     fmt.Sprintf("Invalid arguments for %s: %s", call.Name, call.ArgumentsError),
			IsError:    true,
		}
	}
	execute, err := tool.Execute(ctx, call.Arguments)
	if err != nil {
		errMsg := execute
		if errMsg == "" {
			errMsg = fmt.Sprintf("Error executing %s: %v", call.Name, err)
		}
		return ToolResult{ToolCallID: call.ID, Output: errMsg, IsError: true}
	}
	return ToolResult{
		ToolCallID: call.ID,
		Output:     execute,
		IsError:    false,
	}
}
