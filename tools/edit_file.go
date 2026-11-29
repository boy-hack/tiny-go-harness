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
		Description: "Edit an existing file by replacing one unique text range. Prefer this over rewriting the entire file.",
		Parameters: ObjectSchema([]string{"path", "old_text", "new_text"}, map[string]Schema{
			"path":     StringSchema("File path relative to the workspace, or an absolute path inside it"),
			"old_text": StringSchema("Non-empty existing text, including enough context to match exactly one location"),
			"new_text": StringSchema("Replacement text; may be empty to delete old_text"),
		}),
	}
}

type editFileArgs struct {
	Path    string `json:"path"`
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

func fuzzyReplace(originalContent, oldText, newText string) (string, error) {
	if count := strings.Count(originalContent, oldText); count == 1 {
		return strings.Replace(originalContent, oldText, newText, -1), nil
	} else if count > 1 {
		return "", fmt.Errorf("old_text is not unique: found %d matches; include more surrounding context", count)
	}

	normalizedContent := strings.ReplaceAll(originalContent, "\r\n", "\n")
	normalizedOld := strings.ReplaceAll(oldText, "\r\n", "\n")

	if count := strings.Count(normalizedContent, normalizedOld); count == 1 {
		return strings.Replace(normalizedContent, normalizedOld, newText, 1), nil
	} else if count > 1 {
		return "", fmt.Errorf("old_text is not unique: found %d matches; include more surrounding context", count)
	}

	trimmedOld := strings.TrimSpace(normalizedOld)
	if trimmedOld != "" {
		if count := strings.Count(normalizedContent, trimmedOld); count == 1 {
			return strings.Replace(normalizedContent, trimmedOld, newText, 1), nil
		} else if count > 1 {
			return "", fmt.Errorf("old_text is not unique: found %d matches; include more surrounding context", count)
		}
	}

	return lineByLineReplace(normalizedContent, normalizedOld, newText)
}

func lineByLineReplace(content, oldText, newText string) (string, error) {
	contentLines := strings.Split(content, "\n")
	oldLines := strings.Split(strings.TrimSpace(oldText), "\n")
	if len(oldLines) == 0 || len(contentLines) < len(oldLines) {
		return "", errors.New("old_text not found: use read_file to inspect the current file")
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
				return "", errors.New("old_text is not unique: multiple indentation-insensitive matches; include more surrounding context")
			}
			matchFound = true
			matchStart = i
		}
	}

	if !matchFound {
		return "", errors.New("old_text not found: use read_file to inspect the current file and its indentation")
	}

	newContentLines := append([]string(nil), contentLines[:matchStart]...)
	newContentLines = append(newContentLines, strings.Split(newText, "\n")...)
	newContentLines = append(newContentLines, contentLines[matchStart+len(cleanOldLines):]...)

	return strings.Join(newContentLines, "\n"), nil
}

func (t *EditFileTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input editFileArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("invalid edit_file arguments: %w", err)
	}
	if input.OldText == "" {
		return "", errors.New("old_text must not be empty; use write_file to create or replace an entire file")
	}
	if input.OldText == input.NewText {
		return "", errors.New("old_text and new_text must differ")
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

	newContent, err := fuzzyReplace(originalContent, input.OldText, input.NewText)
	if err != nil {
		return "", err
	}
	newContent = restoreLineEndings(originalContent, newContent)
	if err := writeFileAtomic(fullPath, []byte(newContent)); err != nil {
		return "", fmt.Errorf("write edited file: %w", err)
	}
	return fmt.Sprintf("Successfully edited %s", input.Path), nil
}

func restoreLineEndings(original, updated string) string {
	if !strings.Contains(original, "\r\n") {
		return updated
	}
	return strings.ReplaceAll(strings.ReplaceAll(updated, "\r\n", "\n"), "\n", "\r\n")
}
