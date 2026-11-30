package window

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/boy-hack/tiny-go-harness/compaction"
	"github.com/boy-hack/tiny-go-harness/llm"
)

const (
	keepRecentTokens = 20000
	summaryMaxChars  = 2000
)

const summaryPrefix = "The conversation history before this point was compacted into the following summary:\n\n<summary>\n"
const summarySuffix = "\n</summary>"

type algorithm struct{}

func init() {
	compaction.Register(compaction.Window, func() compaction.Algorithm { return algorithm{} })
}

func (algorithm) Name() string { return string(compaction.Window) }

func (algorithm) Apply(ctx context.Context, req compaction.Request) (compaction.Result, error) {
	if !req.Overflow && (req.Window <= compaction.ReserveTokens || compaction.Tokens(req.History) <= req.Window-compaction.ReserveTokens) {
		return compaction.Result{History: req.History}, nil
	}
	old, recent := splitRecent(req.History)
	if len(old) == 0 {
		return compaction.Result{History: req.History}, nil
	}
	if req.Summarize == nil {
		return compaction.Result{}, errors.New("window compaction requires a summarizer")
	}
	if req.OnStart != nil {
		req.OnStart(compaction.Tokens(req.History))
	}
	system, err := systemPrompt()
	if err != nil {
		return compaction.Result{}, err
	}
	user, err := userPrompt(previousSummary(old))
	if err != nil {
		return compaction.Result{}, err
	}
	text, stop, err := req.Summarize(ctx, system, transcript(old)+"\n\n"+user, 2048)
	if err != nil {
		return compaction.Result{}, err
	}
	if stop == string(llm.StopError) || stop == string(llm.StopLength) || strings.TrimSpace(text) == "" {
		return compaction.Result{}, errors.New("summary was incomplete")
	}
	read, modified := touchedFiles(old)
	summary := summaryPrefix + strings.TrimSpace(withFiles(text, read, modified)) + summarySuffix
	out := []llm.Turn{req.History[0], compaction.TextTurn(llm.RoleUser, summary)}
	out = append(out, recent...)
	return compaction.Result{History: out, Summary: summary, Changed: true}, nil
}

func splitRecent(turns []llm.Turn) (old, recent []llm.Turn) {
	used := 0
	cut := len(turns)
	for i := len(turns) - 1; i >= 0; i-- {
		used += compaction.Tokens(turns[i : i+1])
		if used > keepRecentTokens {
			cut = nextCut(turns, i)
			break
		}
		cut = i
	}
	return append([]llm.Turn(nil), turns[:cut]...), append([]llm.Turn(nil), turns[cut:]...)
}

func nextCut(turns []llm.Turn, index int) int {
	for i := index; i < len(turns); i++ {
		if cuttable(turns[i]) {
			return i
		}
	}
	for i := index; i >= 0; i-- {
		if cuttable(turns[i]) {
			return i
		}
	}
	return index
}

func cuttable(turn llm.Turn) bool {
	switch turn.Role {
	case llm.RoleUser, llm.RoleAssistant:
		return !turn.IsToolResult()
	default:
		return false
	}
}

func transcript(turns []llm.Turn) string {
	var b strings.Builder
	for _, turn := range turns {
		if isSummary(turn) {
			b.WriteString("previous summary:\n")
			b.WriteString(summaryBody(turn.Text()))
			b.WriteString("\n\n")
			continue
		}
		b.WriteString(string(turn.Role))
		b.WriteString(": ")
		if text := turn.Text(); text != "" {
			b.WriteString(text)
		}
		for _, call := range turn.ToolUses() {
			b.WriteString("\ntool ")
			b.WriteString(call.Name)
			b.WriteByte(' ')
			b.Write(call.Input)
		}
		for _, result := range turn.ToolResults() {
			b.WriteString("\ntool result")
			if result.IsError {
				b.WriteString(" error")
			}
			b.WriteString(": ")
			b.WriteString(limitText(compaction.ToolResultText(result), summaryMaxChars))
		}
		b.WriteString("\n\n")
	}
	return b.String()
}

func touchedFiles(turns []llm.Turn) (read, modified []string) {
	readSet := map[string]bool{}
	modifiedSet := map[string]bool{}
	for _, turn := range turns {
		for _, call := range turn.ToolUses() {
			path := argumentPath(call.Input)
			if path == "" {
				continue
			}
			switch call.Name {
			case "read_file":
				readSet[path] = true
			case "edit_file", "write_file":
				modifiedSet[path] = true
			}
		}
	}
	for path := range readSet {
		if !modifiedSet[path] {
			read = append(read, path)
		}
	}
	for path := range modifiedSet {
		modified = append(modified, path)
	}
	sort.Strings(read)
	sort.Strings(modified)
	return read, modified
}

func withFiles(summary string, read, modified []string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(summary))
	if len(read) > 0 {
		b.WriteString("\n\n<read-files>\n")
		b.WriteString(strings.Join(read, "\n"))
		b.WriteString("\n</read-files>")
	}
	if len(modified) > 0 {
		b.WriteString("\n\n<modified-files>\n")
		b.WriteString(strings.Join(modified, "\n"))
		b.WriteString("\n</modified-files>")
	}
	return b.String()
}

func isSummary(turn llm.Turn) bool {
	return turn.Role == llm.RoleUser && strings.Contains(turn.Text(), "<summary>")
}

func summaryBody(text string) string {
	start := strings.Index(text, "<summary>")
	end := strings.LastIndex(text, "</summary>")
	if start < 0 || end < 0 || end < start {
		return strings.TrimSpace(text)
	}
	return strings.TrimSpace(text[start+len("<summary>") : end])
}

func previousSummary(turns []llm.Turn) string {
	for _, turn := range turns {
		if isSummary(turn) {
			return summaryBody(turn.Text())
		}
	}
	return ""
}

func argumentPath(raw json.RawMessage) string {
	var args map[string]any
	if json.Unmarshal(raw, &args) != nil {
		return ""
	}
	path, _ := args["path"].(string)
	return strings.TrimSpace(path)
}

func limitText(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return text[:max] + "\n\n[truncated]"
}
