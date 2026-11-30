package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

type EditFileTool struct {
	workDir string
}

func NewEditFileTool(workDir string) *EditFileTool { return &EditFileTool{workDir: workDir} }

func (t *EditFileTool) Name() string {
	return "edit_file"
}
func (t *EditFileTool) Definition() Tool {
	return Tool{
		Name:        t.Name(),
		Description: "Edit an existing file by replacing one unique text range (old_text/new_text) or multiple sequential ranges atomically (edits). Prefer this over rewriting the entire file.",
		Parameters: ObjectSchema([]string{"path"}, map[string]Schema{
			"path":     StringSchema("File path relative to the workspace, or an absolute path inside it"),
			"old_text": StringSchema("Non-empty existing text, including enough context to match exactly one location"),
			"new_text": StringSchema("Replacement text; may be empty to delete old_text"),
			"edits": {
				Type:        "array",
				Description: "Optional list of sequential replacements applied atomically instead of a single old_text/new_text pair",
				Items: &Schema{
					Type:     "object",
					Required: []string{"old_text", "new_text"},
					Properties: map[string]Schema{
						"old_text": StringSchema("Non-empty existing text matching exactly one location"),
						"new_text": StringSchema("Replacement text; may be empty to delete old_text"),
					},
				},
			},
		}),
	}
}

type editHunk struct {
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

type editFileArgs struct {
	Path    string     `json:"path"`
	OldText string     `json:"old_text"`
	NewText string     `json:"new_text"`
	Edits   []editHunk `json:"edits"`
}

type editSpan struct {
	startLine int
	endLine   int
}

func fuzzyReplace(originalContent, oldText, newText string) (string, editSpan, error) {
	if count := strings.Count(originalContent, oldText); count == 1 {
		idx := strings.Index(originalContent, oldText)
		span := computeSpan(originalContent, idx, newText)
		return originalContent[:idx] + newText + originalContent[idx+len(oldText):], span, nil
	} else if count > 1 {
		return "", editSpan{}, fmt.Errorf("old_text is not unique: found %d matches; include more surrounding context", count)
	}

	normalizedContent := strings.ReplaceAll(originalContent, "\r\n", "\n")
	normalizedOld := strings.ReplaceAll(oldText, "\r\n", "\n")
	normalizedNew := strings.ReplaceAll(newText, "\r\n", "\n")

	if count := strings.Count(normalizedContent, normalizedOld); count == 1 {
		idx := strings.Index(normalizedContent, normalizedOld)
		span := computeSpan(normalizedContent, idx, normalizedNew)
		return normalizedContent[:idx] + normalizedNew + normalizedContent[idx+len(normalizedOld):], span, nil
	} else if count > 1 {
		return "", editSpan{}, fmt.Errorf("old_text is not unique: found %d matches; include more surrounding context", count)
	}

	return lineByLineReplace(normalizedContent, normalizedOld, normalizedNew)
}

func computeSpan(content string, byteOffset int, replacement string) editSpan {
	startLine := strings.Count(content[:byteOffset], "\n") + 1
	addedLines := strings.Count(replacement, "\n")
	return editSpan{startLine: startLine, endLine: startLine + addedLines}
}

func lineByLineReplace(content, oldText, newText string) (string, editSpan, error) {
	contentLines := strings.Split(content, "\n")
	oldLines := trimBlankEdgeLines(strings.Split(oldText, "\n"))
	if len(oldLines) == 0 || len(contentLines) < len(oldLines) {
		return "", editSpan{}, errors.New("old_text not found: use read_file to inspect the current file")
	}

	cleanOldLines := make([]string, len(oldLines))
	for i, line := range oldLines {
		cleanOldLines[i] = strings.TrimSpace(line)
	}

	var matchStart int
	var matchFound bool
	for i := 0; i <= len(contentLines)-len(cleanOldLines); i++ {
		match := true
		for j := 0; j < len(cleanOldLines); j++ {
			if strings.TrimSpace(contentLines[i+j]) != cleanOldLines[j] {
				match = false
				break
			}
		}
		if match {
			if matchFound {
				return "", editSpan{}, errors.New("old_text is not unique: multiple indentation-insensitive matches; include more surrounding context")
			}
			matchFound = true
			matchStart = i
		}
	}

	if !matchFound {
		return "", editSpan{}, errors.New("old_text not found: use read_file to inspect the current file and its indentation")
	}

	matchedLines := contentLines[matchStart : matchStart+len(cleanOldLines)]
	reindented, err := reindentReplacement(oldLines, matchedLines, newText)
	if err != nil {
		return "", editSpan{}, err
	}

	newContentLines := append([]string(nil), contentLines[:matchStart]...)
	newContentLines = append(newContentLines, reindented...)
	newContentLines = append(newContentLines, contentLines[matchStart+len(cleanOldLines):]...)

	endLine := matchStart + len(reindented)
	if endLine < matchStart+1 {
		endLine = matchStart + 1
	}
	return strings.Join(newContentLines, "\n"), editSpan{startLine: matchStart + 1, endLine: endLine}, nil
}

func trimBlankEdgeLines(lines []string) []string {
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return lines[start:end]
}

func leadingIndent(line string) string {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[:i]
}

func commonNonBlankIndent(lines []string) string {
	first := true
	var prefix string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := leadingIndent(line)
		if first {
			prefix = indent
			first = false
			continue
		}
		limit := min(len(prefix), len(indent))
		j := 0
		for j < limit && prefix[j] == indent[j] {
			j++
		}
		prefix = prefix[:j]
	}
	return prefix
}

func reindentReplacement(oldLines, matchedLines []string, newText string) ([]string, error) {
	oldBase := commonNonBlankIndent(oldLines)
	matchedBase := commonNonBlankIndent(matchedLines)
	for i := range oldLines {
		if strings.TrimSpace(oldLines[i]) == "" {
			continue
		}
		oldRel := strings.TrimPrefix(leadingIndent(oldLines[i]), oldBase)
		matchedRel := strings.TrimPrefix(leadingIndent(matchedLines[i]), matchedBase)
		if oldRel != matchedRel {
			return nil, errors.New("old_text indentation does not match file structure; read_file and provide exact indentation")
		}
	}
	if newText == "" {
		return nil, nil
	}
	rawNewLines := strings.Split(newText, "\n")
	if len(rawNewLines) > 1 && rawNewLines[len(rawNewLines)-1] == "" && !strings.HasSuffix(oldLines[len(oldLines)-1], "\n") {
		rawNewLines = rawNewLines[:len(rawNewLines)-1]
	}
	out := make([]string, len(rawNewLines))
	for i, line := range rawNewLines {
		if strings.TrimSpace(line) == "" {
			out[i] = ""
			continue
		}
		indent := leadingIndent(line)
		body := line[len(indent):]
		if oldBase != "" && !strings.HasPrefix(indent, oldBase) {
			return nil, errors.New("new_text indentation is shallower than old_text base indentation; provide exact indentation")
		}
		out[i] = matchedBase + strings.TrimPrefix(indent, oldBase) + body
	}
	return out, nil
}

func (t *EditFileTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input editFileArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("invalid edit_file arguments: %w", err)
	}
	hunks, err := normalizeEditHunks(input)
	if err != nil {
		return "", err
	}
	fullPath, err := resolvePath(t.workDir, input.Path)
	if err != nil {
		return "", err
	}
	unlock := lockFile(fullPath)
	defer unlock()
	contextBytes, err := os.ReadFile(fullPath)
	if err != nil {
		return "", fmt.Errorf("read file for editing: %w", err)
	}

	originalContent := string(contextBytes)
	updated := originalContent
	spans := make([]string, 0, len(hunks))
	for i, hunk := range hunks {
		var span editSpan
		updated, span, err = fuzzyReplace(updated, hunk.OldText, hunk.NewText)
		if err != nil {
			if len(hunks) > 1 {
				return "", fmt.Errorf("edit %d/%d failed (no changes written): %w", i+1, len(hunks), err)
			}
			return "", err
		}
		if span.startLine == span.endLine {
			spans = append(spans, fmt.Sprintf("L%d", span.startLine))
		} else {
			spans = append(spans, fmt.Sprintf("L%d-L%d", span.startLine, span.endLine))
		}
	}

	newContent := restoreLineEndings(originalContent, updated)
	if err := writeFileAtomic(fullPath, []byte(newContent)); err != nil {
		return "", fmt.Errorf("write edited file: %w", err)
	}
	if len(hunks) == 1 {
		return fmt.Sprintf("Successfully edited %s (%s)", input.Path, spans[0]), nil
	}
	return fmt.Sprintf("Successfully applied %d edits to %s (%s)", len(hunks), input.Path, strings.Join(spans, ", ")), nil
}

func normalizeEditHunks(input editFileArgs) ([]editHunk, error) {
	if len(input.Edits) > 0 {
		if input.OldText != "" || input.NewText != "" {
			return nil, errors.New("provide either old_text/new_text or edits, not both")
		}
		for i, hunk := range input.Edits {
			if hunk.OldText == "" {
				return nil, fmt.Errorf("edit %d: old_text must not be empty", i+1)
			}
			if hunk.OldText == hunk.NewText {
				return nil, fmt.Errorf("edit %d: old_text and new_text must differ", i+1)
			}
		}
		return input.Edits, nil
	}
	if input.OldText == "" {
		return nil, errors.New("old_text must not be empty; use write_file to create or replace an entire file")
	}
	if input.OldText == input.NewText {
		return nil, errors.New("old_text and new_text must differ")
	}
	return []editHunk{{OldText: input.OldText, NewText: input.NewText}}, nil
}

func restoreLineEndings(original, updated string) string {
	if !strings.Contains(original, "\r\n") {
		return updated
	}
	return strings.ReplaceAll(strings.ReplaceAll(updated, "\r\n", "\n"), "\n", "\r\n")
}
