package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/boy-hack/tiny-go-harness/harness/skills"
	"github.com/boy-hack/tiny-go-harness/internal/prompts"
	"github.com/boy-hack/tiny-go-harness/llm"
	"github.com/boy-hack/tiny-go-harness/tools"
)

const (
	maxAgentDepth = 3
	maxAgentTurns = 20
)

type agentDepthKey struct{}

func (a *Agent) runAgentTool(ctx context.Context, mode, roleName, task string) (string, error) {
	if agentDepth(ctx) >= maxAgentDepth {
		return "", fmt.Errorf("agent depth %d exceeded", maxAgentDepth)
	}
	if roleName == "" {
		roleName = strings.TrimSpace(a.cfg.Role)
		if roleName == "" {
			roleName = "coder"
		}
	}
	role, err := prompts.LoadRole(roleName)
	if err != nil {
		return "", err
	}
	parent := a.cfg
	childCfg := *parent
	childCfg.Tools = filterTools(parent.Tools, role.Tools)
	childCfg.Servers = nil
	childCfg.Skills = nil
	childCfg.Goal = nil
	childCfg.Role = roleName
	childCfg.MaxTurns = maxAgentTurns
	child, err := New(childCfg, task)
	if err != nil {
		return "", err
	}
	defer child.Close()
	if mode == "fork" {
		child.SetHistory(completedHistory(a.History()))
	}
	childCtx := context.WithValue(ctx, agentDepthKey{}, agentDepth(ctx)+1)
	events := child.Run(childCtx)
	var final string
	var runErr error
	for event := range events {
		switch event := event.(type) {
		case FinalResponse:
			final = event.Text
		case AgentEnd:
			runErr = event.Error
		}
	}
	if runErr != nil {
		if strings.TrimSpace(final) == "" {
			return "", runErr
		}
		return final + "\n\n[agent error: " + runErr.Error() + "]", nil
	}
	if strings.TrimSpace(final) == "" {
		return "", errors.New("agent returned no final text")
	}
	return final, nil
}

func filterTools(parent tools.Registry, allow []string) tools.Registry {
	next := tools.NewRegistry()
	if parent == nil {
		return next
	}
	allowed := map[string]bool{}
	for _, name := range allow {
		name = strings.TrimSpace(name)
		if name != "" && name != "agent" {
			allowed[name] = true
		}
	}
	for _, def := range parent.GetAvailableTools() {
		if def.Name == "agent" {
			continue
		}
		if len(allowed) > 0 && !allowed[def.Name] {
			continue
		}
		if tool, ok := parent.Get(def.Name); ok {
			next.Register(tool)
		}
	}
	return next
}

func listedSkills(loaded *skills.SkillManage) []skills.Skill {
	if loaded == nil {
		return nil
	}
	return loaded.ListAvailable()
}

func completedHistory(history []llm.Turn) []llm.Turn {
	end := len(history)
	if end == 0 {
		return nil
	}
	last := history[end-1]
	if last.Role == llm.RoleAssistant && len(last.ToolUses()) > 0 {
		end--
	}
	i := end
	for i > 0 {
		turn := history[i-1]
		if turn.Role == llm.RoleSystem {
			break
		}
		if turn.Role == llm.RoleAssistant && len(turn.ToolUses()) == 0 && strings.TrimSpace(turn.Text()) != "" {
			break
		}
		i--
	}
	if i > 0 && history[i-1].Role == llm.RoleAssistant && len(history[i-1].ToolUses()) == 0 {
		return append([]llm.Turn(nil), history[:i]...)
	}
	if len(history) > 0 && history[0].Role == llm.RoleSystem {
		return []llm.Turn{history[0]}
	}
	return nil
}

func agentDepth(ctx context.Context) int {
	depth, _ := ctx.Value(agentDepthKey{}).(int)
	return depth
}
