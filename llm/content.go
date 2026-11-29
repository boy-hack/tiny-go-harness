package llm

import "encoding/json"

type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

type BlockType string

const (
	BlockText       BlockType = "text"
	BlockThinking   BlockType = "thinking"
	BlockToolUse    BlockType = "tool_use"
	BlockToolResult BlockType = "tool_result"
	BlockImage      BlockType = "image"
)

// ContentBlock is one piece of content. Which fields apply depends on Type.
type ContentBlock struct {
	Type BlockType

	Text string

	Thinking  string
	Signature string

	ID               string
	Name             string
	Input            json.RawMessage
	ArgumentsError   string
	ThoughtSignature string

	ToolUseID string
	Content   []ContentBlock
	IsError   bool

	MediaType string
	Data      []byte
}

func textOf(blocks []ContentBlock) string {
	var text string
	for _, block := range blocks {
		if block.Type == BlockText {
			text += block.Text
		}
	}
	return text
}

func thinkingOf(blocks []ContentBlock) string {
	var text string
	for _, block := range blocks {
		if block.Type != BlockThinking {
			continue
		}
		if text != "" {
			text += "\n"
		}
		text += block.Thinking
	}
	return text
}

func toolUsesOf(blocks []ContentBlock) []ContentBlock {
	var out []ContentBlock
	for _, block := range blocks {
		if block.Type == BlockToolUse {
			out = append(out, block)
		}
	}
	return out
}

func toolResultsOf(blocks []ContentBlock) []ContentBlock {
	var out []ContentBlock
	for _, block := range blocks {
		if block.Type == BlockToolResult {
			out = append(out, block)
		}
	}
	return out
}
