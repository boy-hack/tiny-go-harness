package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type AgentRunner func(ctx context.Context, mode, role, prompt string) (string, error)

type AgentTool struct {
	run AgentRunner
}

func NewAgentTool(run AgentRunner) *AgentTool { return &AgentTool{run: run} }

func (*AgentTool) Name() string { return "agent" }

func (t *AgentTool) Definition() Tool {
	return Tool{
		Name:        t.Name(),
		Description: "Delegate a self-contained task to a subagent and return only its final text. Use spawn for a fresh context or fork to inherit the parent's completed conversation.",
		Parameters: ObjectSchema([]string{"mode", "prompt"}, map[string]Schema{
			"mode":   EnumSchema("Delegation mode: spawn starts fresh; fork inherits completed history", "spawn", "fork"),
			"role":   StringSchema("Subagent role (default: explorer)"),
			"prompt": StringSchema("Self-contained task for the subagent"),
		}),
	}
}

type agentArgs struct {
	Mode   string `json:"mode"`
	Role   string `json:"role"`
	Prompt string `json:"prompt"`
}

func (t *AgentTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if t.run == nil {
		return "", errors.New("agent runner is not configured")
	}
	var input agentArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("invalid agent arguments: %w", err)
	}
	input.Mode = strings.ToLower(strings.TrimSpace(input.Mode))
	if input.Mode != "spawn" && input.Mode != "fork" {
		return "", errors.New("mode must be spawn or fork")
	}
	input.Prompt = strings.TrimSpace(input.Prompt)
	if input.Prompt == "" {
		return "", errors.New("prompt must not be empty")
	}
	return t.run(ctx, input.Mode, strings.TrimSpace(input.Role), input.Prompt)
}
