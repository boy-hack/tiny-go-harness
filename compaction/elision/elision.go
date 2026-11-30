package elision

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/boy-hack/tiny-go-harness/compaction"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const (
	keepTurns   = 4
	minBytes    = 1000
	headLines   = 8
	tailLines   = 4
	summaryMark = "[conversation summary so far]"
	elisionMark = "[earlier output elided]"
)

type algorithm struct{}

func init() {
	compaction.Register(compaction.Elision, func() compaction.Algorithm { return algorithm{} })
}

func (algorithm) Name() string { return string(compaction.Elision) }

func (algorithm) Apply(ctx context.Context, req compaction.Request) (compaction.Result, error) {
	history := compaction.CloneTurns(req.History)
	elideAt, summarizeAt := triggers(req.Window)
	changed := false
	started := false
	notifyStart := func() {
		if !started && req.OnStart != nil {
			started = true
			req.OnStart(compaction.Tokens(req.History))
		}
	}
	if compaction.Tokens(history) >= elideAt {
		if n := elideOld(history, elideAt); n > 0 {
			notifyStart()
			changed = true
		}
	}
	if !req.Overflow && compaction.Tokens(history) < summarizeAt {
		return compaction.Result{History: history, Changed: changed}, nil
	}
	span, recent := splitRecent(history)
	if userTurns(span) == 0 {
		return compaction.Result{History: history, Changed: changed}, nil
	}
	if req.Summarize == nil {
		return compaction.Result{}, errors.New("elision compaction requires a summarizer")
	}
	notifyStart()
	system, err := systemPrompt()
	if err != nil {
		return compaction.Result{}, err
	}
	text, _, err := req.Summarize(ctx, system, transcript(span), 2048)
	if err != nil {
		return compaction.Result{}, err
	}
	if strings.TrimSpace(text) == "" {
		return compaction.Result{}, errors.New("summary was incomplete")
	}
	summary := summaryMark + "\n" + strings.TrimSpace(text)
	head := keptHead(history)
	out := append(append([]llm.Turn{}, head...), compaction.TextTurn(llm.RoleSystem, summary))
	out = append(out, recent...)
	return compaction.Result{History: out, Summary: summary, Changed: true}, nil
}

func triggers(window int) (elide, summarize int) {
	if window <= compaction.ReserveTokens {
		return window / 2, window
	}
	summarize = window - compaction.ReserveTokens
	return summarize / 2, summarize
}

func elideOld(turns []llm.Turn, limit int) int {
	cut := frontCut(turns, limit)
	n := 0
	for i := 0; i < cut; i++ {
		for j := range turns[i].Content {
			block := &turns[i].Content[j]
			if block.Type != llm.BlockToolResult {
				continue
			}
			text := compaction.ToolResultText(*block)
			if len(text) <= minBytes {
				continue
			}
			elided, dropped := elideText(text)
			if dropped == 0 {
				continue
			}
			compaction.SetToolResultText(block, elided)
			n++
		}
	}
	return n
}

func frontCut(turns []llm.Turn, limit int) int {
	cut := compaction.KeepFrom(turns, keepTurns)
	batch := limit / 8
	if batch < 1 {
		batch = 1
	}
	if batch == 0 {
		return cut
	}
	whole := (compaction.Tokens(turns[:cut]) / batch) * batch
	if whole == 0 {
		return 0
	}
	total := 0
	for i := 0; i < cut; i++ {
		total += compaction.Tokens(turns[i : i+1])
		if total > whole {
			return i
		}
	}
	return cut
}

func elideText(content string) (string, int) {
	lines := strings.Split(content, "\n")
	if len(lines) <= headLines+tailLines {
		return content, 0
	}
	dropped := len(lines) - headLines - tailLines
	kept := append([]string{}, lines[:headLines]...)
	kept = append(kept, fmt.Sprintf("%s [%d lines of earlier output elided; re-run the command if you need them]", elisionMark, dropped))
	kept = append(kept, lines[len(lines)-tailLines:]...)
	return strings.Join(kept, "\n"), dropped
}

func splitRecent(turns []llm.Turn) (span, recent []llm.Turn) {
	cut := compaction.KeepFrom(turns, keepTurns)
	if cut <= 0 {
		return nil, turns
	}
	return turns[:cut], turns[cut:]
}

func userTurns(turns []llm.Turn) int {
	n := 0
	for _, turn := range turns {
		if compaction.UserTurn(turn) {
			n++
		}
	}
	return n
}

func keptHead(turns []llm.Turn) []llm.Turn {
	var head []llm.Turn
	for _, turn := range turns {
		if turn.Role != llm.RoleSystem || strings.Contains(turn.Text(), summaryMark) {
			break
		}
		head = append(head, turn)
	}
	if len(head) == 0 && len(turns) > 0 {
		head = []llm.Turn{turns[0]}
	}
	return head
}

func transcript(turns []llm.Turn) string {
	var b strings.Builder
	for _, turn := range turns {
		switch {
		case strings.Contains(turn.Text(), summaryMark):
			b.WriteString("PRIOR SUMMARY: ")
		case turn.IsToolResult():
			b.WriteString("TOOL RESULT: ")
		case turn.Role == llm.RoleAssistant:
			b.WriteString("ASSISTANT: ")
		default:
			b.WriteString("USER: ")
		}
		b.WriteString(turn.Text())
		for _, result := range turn.ToolResults() {
			b.WriteString(compaction.ToolResultText(result))
		}
		b.WriteByte('\n')
	}
	return b.String()
}
