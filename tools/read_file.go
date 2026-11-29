package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

const (
	defaultReadLines = 200
	maxReadLines     = 2000
	maxOutputBytes   = 64 << 10
)

type ReadFileOptions struct {
	DefaultLines   int
	MaxLines       int
	MaxOutputBytes int
}

type ReadFileTool struct {
	workDir        string
	defaultLines   int
	maxLines       int
	maxOutputBytes int
}

func NewReadFileTool(workDir string, options ...ReadFileOptions) *ReadFileTool {
	opts := ReadFileOptions{DefaultLines: defaultReadLines, MaxLines: maxReadLines, MaxOutputBytes: maxOutputBytes}
	if len(options) > 0 {
		opts = options[0]
	}
	if opts.DefaultLines <= 0 {
		opts.DefaultLines = defaultReadLines
	}
	if opts.MaxLines <= 0 {
		opts.MaxLines = maxReadLines
	}
	if opts.MaxLines < opts.DefaultLines {
		opts.MaxLines = opts.DefaultLines
	}
	if opts.MaxOutputBytes <= 0 {
		opts.MaxOutputBytes = maxOutputBytes
	}
	return &ReadFileTool{workDir: workDir, defaultLines: opts.DefaultLines, maxLines: opts.MaxLines, maxOutputBytes: opts.MaxOutputBytes}
}

func (t ReadFileTool) Name() string {
	return "read_file"
}
func (t ReadFileTool) Definition() Tool {
	return Tool{
		Name:        t.Name(),
		Description: "Read a UTF-8 text file from the workspace. Use offset and limit to continue through large files.",
		Parameters: ObjectSchema([]string{"path"}, map[string]Schema{
			"path":   StringSchema("File path relative to the workspace, or an absolute path inside it"),
			"offset": IntegerSchema("First line to read, starting at 1 (default: 1); -1 reads the whole file up to the byte limit"),
			"limit":  IntegerSchema("Maximum number of lines to return"),
		}),
	}
}

type readFileArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

func (t ReadFileTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input readFileArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("invalid read_file arguments: %w", err)
	}
	fullPath, err := resolvePath(t.workDir, input.Path)
	if err != nil {
		return "", err
	}
	file, err := os.Open(fullPath)
	if err != nil {
		return "", fmt.Errorf("open file: %w", err)
	}
	defer file.Close()
	probe := make([]byte, 8192)
	n, _ := file.Read(probe)
	if bytes.Contains(probe[:n], []byte{0}) {
		return "", fmt.Errorf("%s looks like a binary file", input.Path)
	}
	if _, err := file.Seek(0, 0); err != nil {
		return "", err
	}
	if input.Offset < -1 {
		return "", errors.New("offset must be -1 to read the whole file, or a positive line number")
	}
	offset := input.Offset
	readAll := offset == -1
	if offset == 0 || readAll {
		offset = 1
	}
	limit := input.Limit
	if readAll {
		limit = int(^uint(0) >> 1)
	} else if limit <= 0 {
		limit = t.defaultLines
	}
	if limit > t.maxLines {
		limit = t.maxLines
	}
	type numberedLine struct {
		number int
		text   string
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	lineNo := 0
	lines := make([]numberedLine, 0, limit)
	more := false
	for scanner.Scan() {
		lineNo++
		if lineNo < offset {
			continue
		}
		if len(lines) == limit {
			more = true
			break
		}
		lines = append(lines, numberedLine{number: lineNo, text: scanner.Text()})
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read file: %w", err)
	}
	if len(lines) == 0 {
		if offset > lineNo {
			return "", fmt.Errorf("offset %d is beyond end of file (%d lines)", offset, lineNo)
		}
		return "(file is empty)", nil
	}
	var text strings.Builder
	last := offset - 1
	for _, line := range lines {
		if last >= offset {
			text.WriteByte('\n')
		}
		text.WriteString(line.text)
		last = line.number
		if text.Len() >= t.maxOutputBytes {
			more = true
			break
		}
	}
	output := limitText(text.String(), t.maxOutputBytes, false)
	if more {
		output += fmt.Sprintf("\n\n[Output truncated after line %d. Use offset=%d and a smaller limit to continue.]", last, last+1)
	}
	return output, nil
}
