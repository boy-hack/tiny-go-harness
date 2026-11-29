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
	"time"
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

	out, err := cmd.CombinedOutput()
	outputStr := limitText(string(out), t.maxOutputBytes, true)

	if timeoutCtx.Err() == context.DeadlineExceeded {
		return outputStr + fmt.Sprintf("\n\n[command timed out after %s]", timeout), nil
	}
	if err != nil {
		code := -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		}
		return fmt.Sprintf("%s\n\n[exit code %d]", outputStr, code), nil
	}
	if outputStr == "" {
		return "(command completed successfully with no output)", nil
	}
	return outputStr, nil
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
