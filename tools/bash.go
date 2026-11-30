package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type BashOptions struct {
	Timeout        time.Duration
	MaxOutputBytes int
}

type BashTool struct {
	workDir        string
	timeout        time.Duration
	maxOutputBytes int
}

func NewBashTool(workDir string, options ...BashOptions) *BashTool {
	opts := BashOptions{Timeout: 30 * time.Second, MaxOutputBytes: maxOutputBytes}
	if len(options) > 0 {
		opts = options[0]
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	if opts.MaxOutputBytes <= 0 {
		opts.MaxOutputBytes = maxOutputBytes
	}
	return &BashTool{workDir: workDir, timeout: opts.Timeout, maxOutputBytes: opts.MaxOutputBytes}
}

func (t *BashTool) Name() string {
	return "bash"
}

func (t *BashTool) Definition() Tool {
	shell := "bash"
	if runtime.GOOS == "windows" && shellProgram()[0] == "cmd.exe" {
		shell = "cmd.exe"
	}
	return Tool{Name: t.Name(),
		Description: "Execute a " + shell + " command in the workspace and return combined stdout and stderr.",
		Parameters: ObjectSchema([]string{"command"}, map[string]Schema{
			"command":   StringSchema("Shell command to execute"),
			"timeout_s": IntegerSchema("Timeout in seconds (default: 30)"),
		}),
	}
}

type bashArgs struct {
	Command string `json:"command"`
	Timeout int    `json:"timeout_s"`
}

func (t *BashTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {

	var input bashArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("invalid bash arguments: %w", err)
	}
	if strings.TrimSpace(input.Command) == "" {
		return "", errors.New("command must not be empty")
	}
	timeout := t.timeout
	if input.Timeout > 0 {
		timeout = time.Duration(input.Timeout) * time.Second
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	program := shellProgram()
	cmd := exec.CommandContext(timeoutCtx, program[0], append(program[1:], input.Command)...)
	cmd.Dir = t.workDir
	cmd.WaitDelay = 2 * time.Second
	buf := newTailBuffer(t.maxOutputBytes)
	cmd.Stdout = buf
	cmd.Stderr = buf

	cleanup, err := startProcessTree(timeoutCtx, cmd)
	if err != nil {
		return "", fmt.Errorf("start command: %w", err)
	}
	waitErr := cmd.Wait()
	cleanup()

	outputStr := buf.String()

	if timeoutCtx.Err() == context.DeadlineExceeded {
		msg := strings.TrimRight(outputStr, "\n")
		if msg != "" {
			msg += "\n\n"
		}
		msg += fmt.Sprintf("[command timed out after %s]", timeout)
		return msg, fmt.Errorf("command timed out after %s", timeout)
	}
	if ctx.Err() != nil {
		msg := strings.TrimRight(outputStr, "\n")
		if msg != "" {
			msg += "\n\n"
		}
		msg += "[command canceled]"
		return msg, ctx.Err()
	}
	if waitErr != nil {
		code := -1
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
		}
		msg := strings.TrimRight(outputStr, "\n")
		if msg != "" {
			msg += "\n\n"
		}
		msg += fmt.Sprintf("[exit code %d]", code)
		return msg, fmt.Errorf("command exited with code %d", code)
	}
	if outputStr == "" {
		return "(command completed successfully with no output)", nil
	}
	return outputStr, nil
}

// tailBuffer keeps at most maxBytes of the tail of a stream in bounded memory.
type tailBuffer struct {
	mu        sync.Mutex
	maxBytes  int
	buf       []byte
	truncated bool
}

func newTailBuffer(maxBytes int) *tailBuffer {
	if maxBytes <= 0 {
		maxBytes = maxOutputBytes
	}
	return &tailBuffer{maxBytes: maxBytes}
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	total := len(p)
	if total >= b.maxBytes {
		b.buf = append(b.buf[:0], p[total-b.maxBytes:]...)
		b.truncated = true
		return total, nil
	}
	overflow := len(b.buf) + total - b.maxBytes
	if overflow > 0 {
		copy(b.buf, b.buf[overflow:])
		b.buf = b.buf[:len(b.buf)-overflow]
		b.truncated = true
	}
	b.buf = append(b.buf, p...)
	return total, nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.truncated {
		return string(b.buf)
	}
	data := b.buf
	for len(data) > 0 && !utf8.RuneStart(data[0]) {
		data = data[1:]
	}
	return "\n\n[truncated] " + string(data)
}

func shellProgram() []string {
	if runtime.GOOS != "windows" {
		return []string{"bash", "-c"}
	}
	if path, err := exec.LookPath("bash"); err == nil {
		return []string{path, "-c"}
	}
	for _, candidate := range []string{
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
		`C:\msys64\usr\bin\bash.exe`,
	} {
		if _, err := os.Stat(candidate); err == nil {
			return []string{candidate, "-c"}
		}
	}
	return []string{"cmd.exe", "/C"}
}
