package compaction

import (
	"encoding/json"
	"strings"

	"github.com/boy-hack/tiny-go-harness/llm"
)

func Tokens(turns []llm.Turn) int {
	n := 0
	for _, turn := range turns {
		n += len(turn.Text()) + len(turn.Thinking())
		for _, block := range turn.Content {
			n += len(block.Input) + len(block.Data)
			for _, nested := range block.Content {
				n += len(nested.Text) + len(nested.Input) + len(nested.Data)
			}
		}
	}
	return n / 4
}

func TextTurn(role llm.Role, text string) llm.Turn {
	return llm.Turn{Role: role, Content: []llm.ContentBlock{{Type: llm.BlockText, Text: text}}}
}

func CloneTurns(turns []llm.Turn) []llm.Turn {
	out := make([]llm.Turn, len(turns))
	for i, turn := range turns {
		out[i] = turn
		out[i].Content = cloneBlocks(turn.Content)
	}
	return out
}

func cloneBlocks(blocks []llm.ContentBlock) []llm.ContentBlock {
	if len(blocks) == 0 {
		return nil
	}
	out := make([]llm.ContentBlock, len(blocks))
	for i, block := range blocks {
		out[i] = block
		if len(block.Input) > 0 {
			out[i].Input = append(json.RawMessage(nil), block.Input...)
		}
		if len(block.Data) > 0 {
			out[i].Data = append([]byte(nil), block.Data...)
		}
		out[i].Content = cloneBlocks(block.Content)
	}
	return out
}

func UserTurn(turn llm.Turn) bool {
	return turn.Role == llm.RoleUser && !turn.IsToolResult()
}

func KeepFrom(turns []llm.Turn, keep int) int {
	if keep <= 0 {
		return len(turns)
	}
	seen := 0
	for i := len(turns) - 1; i >= 0; i-- {
		if !UserTurn(turns[i]) {
			continue
		}
		seen++
		if seen >= keep {
			return i
		}
	}
	return 0
}

func ToolResultText(block llm.ContentBlock) string {
	var b strings.Builder
	for _, nested := range block.Content {
		if nested.Type == llm.BlockText {
			b.WriteString(nested.Text)
		}
	}
	return b.String()
}

func SetToolResultText(block *llm.ContentBlock, text string) {
	block.Content = []llm.ContentBlock{{Type: llm.BlockText, Text: text}}
}
