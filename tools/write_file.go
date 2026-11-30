package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type WriteFileTool struct {
	workDir string
}

func NewWriteFileTool(workDir string) *WriteFileTool { return &WriteFileTool{workDir: workDir} }

func (t *WriteFileTool) Name() string {
	return "write_file"
}

func (t *WriteFileTool) Definition() Tool {
	return Tool{
		Name:        t.Name(),
		Description: "Create or completely overwrite a UTF-8 text file. Parent directories are created automatically.",
		Parameters: ObjectSchema([]string{"path", "content"}, map[string]Schema{
			"path":    StringSchema("File path relative to the workspace, or an absolute path inside it"),
			"content": StringSchema("Complete file content"),
		}),
	}
}

type writeFileArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (t *WriteFileTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input writeFileArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("invalid write_file arguments: %w", err)
	}
	fullPath, err := resolvePath(t.workDir, input.Path)
	if err != nil {
		return "", err
	}
	if !utf8.ValidString(input.Content) || strings.IndexByte(input.Content, 0) >= 0 {
		return "", errors.New("content must be valid UTF-8 text without NUL bytes")
	}

	if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
		return "", fmt.Errorf("failed to create directory: %w", err)
	}
	unlock := lockFile(fullPath)
	defer unlock()
	if info, err := os.Stat(fullPath); err == nil && info.IsDir() {
		return "", fmt.Errorf("%s is a directory, not a file", input.Path)
	} else if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect file: %w", err)
	}
	if err := writeFileAtomic(fullPath, []byte(input.Content)); err != nil {
		return "", fmt.Errorf("failed to write file: %w", err)
	}
	return fmt.Sprintf("Successfully wrote %d bytes to %s", len(input.Content), input.Path), nil
}
