package boundary

import (
	"context"
	"errors"
	"strings"

	"github.com/boy-hack/tiny-go-harness/compaction"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const (
	keepRecent      = 8
	microKeep       = 5
	clearedResult   = "[Old tool result content cleared]"
	maxFailures     = 3
	summaryPreamble = "This session is being continued from a previous conversation that ran out of context. The conversation is summarized below:\n\nSummary:\n"
)

var compactableTools = map[string]bool{
	"read_file": true, "bash": true, "edit_file": true, "write_file": true,
}

type algorithm struct{ failures int }

func init() {
	compaction.Register(compaction.Boundary, func() compaction.Algorithm { return &algorithm{} })
}

func (n *algorithm) Name() string { return string(compaction.Boundary) }

func (n *algorithm) Apply(ctx context.Context, req compaction.Request) (compaction.Result, error) {
	history := compaction.CloneTurns(req.History)
	microAt, autoAt := thresholds(req.Window)
	changed := false
	started := false
	notifyStart := func() {
		if !started && req.OnStart != nil {
			started = true
			req.OnStart(req.EffectiveTokens(req.History))
		}
	}
	tokens := req.EffectiveTokens(history)
	if tokens > microAt {
		if clearStaleResults(history) {
			notifyStart()
			changed = true
			tokens = compaction.Tokens(history)
		}
	}
	if req.Overflow || tokens >= autoAt {
		notifyStart()
		out, summary, ok, err := n.auto(ctx, history, req.Summarize)
		if err != nil {
			return compaction.Result{}, err
		}
		if ok {
			return compaction.Result{History: out, Summary: summary, Changed: true}, nil
		}
	}
	return compaction.Result{History: history, Changed: changed}, nil
}

func thresholds(window int) (micro, auto int) {
	reserved := 20000
	if window > 0 && window/5 < reserved {
		reserved = window / 5
	}
	effective := window - reserved
	if effective < 1 {
		effective = window
	}
	buffer := 13000
	switch {
	case effective >= 800000:
		buffer = 50000
	case effective >= 400000:
		buffer = 30000
	}
	if buffer >= effective {
		buffer = effective / 10
	}
	return effective * 6 / 10, effective - buffer
}

func clearStaleResults(turns []llm.Turn) bool {
	var ids []string
	for _, turn := range turns {
		for _, block := range turn.ToolUses() {
			if compactableTools[block.Name] && block.ID != "" {
				ids = append(ids, block.ID)
			}
		}
	}
	if len(ids) <= microKeep {
		return false
	}
	clear := map[string]bool{}
	for _, id := range ids[:len(ids)-microKeep] {
		clear[id] = true
	}
	changed := false
	for i := range turns {
		for j := range turns[i].Content {
			block := &turns[i].Content[j]
			if block.Type != llm.BlockToolResult || !clear[block.ToolUseID] || compaction.ToolResultText(*block) == clearedResult {
				continue
			}
			compaction.SetToolResultText(block, clearedResult)
			changed = true
		}
	}
	return changed
}

func (n *algorithm) auto(ctx context.Context, turns []llm.Turn, summarize compaction.Summarize) ([]llm.Turn, string, bool, error) {
	if n.failures >= maxFailures {
		return turns, "", false, nil
	}
	if summarize == nil {
		return nil, "", false, errors.New("boundary compaction requires a summarizer")
	}
	tail := len(turns) - keepRecent
	if tail < 1 {
		return turns, "", false, nil
	}
	for tail < len(turns) && turns[tail].IsToolResult() {
		tail++
	}
	if tail >= len(turns) || tail == 0 {
		return turns, "", false, nil
	}
	system, err := systemPrompt()
	if err != nil {
		return nil, "", false, err
	}
	text, _, err := summarize(ctx, system, transcript(turns[:tail]), 2048)
	if err != nil {
		n.failures++
		return nil, "", false, err
	}
	if strings.TrimSpace(text) == "" {
		n.failures++
		return nil, "", false, errors.New("summary was incomplete")
	}
	n.failures = 0
	summary := summaryPreamble + strings.TrimSpace(text)
	head := turns[:1]
	if turns[0].Role != llm.RoleSystem {
		head = nil
	}
	out := append(append([]llm.Turn{}, head...), compaction.TextTurn(llm.RoleUser, summary))
	out = append(out, turns[tail:]...)
	return out, summary, true, nil
}

func transcript(turns []llm.Turn) string {
	var b strings.Builder
	for _, turn := range turns {
		b.WriteString(string(turn.Role))
		b.WriteString(": ")
		b.WriteString(turn.Text())
		for _, result := range turn.ToolResults() {
			b.WriteString(compaction.ToolResultText(result))
		}
		b.WriteByte('\n')
	}
	return b.String()
}
