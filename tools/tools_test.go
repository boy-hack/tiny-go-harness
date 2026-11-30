package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestResolvePathStaysInWorkspace(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := resolvePath(root, "a.txt")
	if err != nil || !strings.HasSuffix(got, "a.txt") {
		t.Fatalf("path = %s err = %v", got, err)
	}
	if _, err := resolvePath(root, filepath.Join("..", filepath.Base(outside))); err == nil {
		t.Fatal("parent path was allowed")
	}
	if _, err := resolvePath(root, outside); err == nil {
		t.Fatal("outside absolute path was allowed")
	}
}

func TestLimitTextKeepsRuneBoundary(t *testing.T) {
	got := limitText("你好世界", 8, false)
	if !strings.Contains(got, "[truncated]") {
		t.Fatalf("head = %q", got)
	}
	tail := limitText("你好世界", 8, true)
	if !strings.HasPrefix(tail, "\n\n[truncated]") {
		t.Fatalf("tail = %q", tail)
	}
}

func TestRegistryKeepsRegistrationOrder(t *testing.T) {
	registry := NewRegistry()
	registry.Register(stubTool("write_file"))
	registry.Register(stubTool("read_file"))
	registry.Register(stubTool("write_file"))
	named := registry.GetAvailableTools()
	if len(named) != 2 || named[0].Name != "write_file" || named[1].Name != "read_file" {
		t.Fatalf("tools = %#v", named)
	}
}

func TestLocalToolsUseEnglishDefinitionsAndResults(t *testing.T) {
	root := t.TempDir()
	local := []BaseTool{
		NewReadFileTool(root), NewWriteFileTool(root), NewEditFileTool(root),
		NewBashTool(root), NewGrepTool(root), NewGlobTool(root), NewLsTool(root),
	}
	for _, tool := range local {
		definition := tool.Definition()
		if hasHan(definition.Description) {
			t.Fatalf("%s description = %q", definition.Name, definition.Description)
		}
		for name, property := range definition.Parameters.Properties {
			if hasHan(property.Description) {
				t.Fatalf("%s.%s description = %q", definition.Name, name, property.Description)
			}
		}
		result := NewRegistry()
		result.Register(tool)
		output := result.Execute(context.Background(), ToolCall{Name: definition.Name, Arguments: []byte(`{}`)})
		if hasHan(output.Output) {
			t.Fatalf("%s result = %q", definition.Name, output.Output)
		}
	}
}

func TestEditRejectsEmptyOldText(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	if err := os.WriteFile(path, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewEditFileTool(root)
	_, err := tool.Execute(context.Background(), []byte(`{"path":"a.txt","old_text":"","new_text":"oops"}`))
	if err == nil || !strings.Contains(err.Error(), "old_text must not be empty") {
		t.Fatalf("error = %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "hello" {
		t.Fatalf("content = %q, error = %v", content, err)
	}
}

func TestEditPreservesPythonIndentationOnFuzzyMatch(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "app.py")
	src := "def run(flag):\n    if flag:\n        return 1\n    return 0\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewEditFileTool(root)
	out, err := tool.Execute(context.Background(), []byte(`{
		"path": "app.py",
		"old_text": "if flag:\n    return 1",
		"new_text": "if flag:\n    value = 2\n    return value"
	}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "L2-L4") {
		t.Fatalf("expected changed line span in output, got %q", out)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "def run(flag):\n    if flag:\n        value = 2\n        return value\n    return 0\n"
	if string(got) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", string(got), want)
	}
}

func TestEditRejectsMismatchedRelativeIndentation(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "app.py")
	src := "def run():\n    if a:\n        x = 1\n    y = 2\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewEditFileTool(root)
	_, err := tool.Execute(context.Background(), []byte(`{
		"path": "app.py",
		"old_text": "if a:\n    x = 1\n    y = 2",
		"new_text": "if a:\n    x = 9\n    y = 2"
	}`))
	if err == nil || !strings.Contains(err.Error(), "indentation") {
		t.Fatalf("expected indentation mismatch error, got %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != src {
		t.Fatalf("file should be unchanged, got:\n%s", string(got))
	}
}

func TestEditMultiHunkAtomicSuccessAndRollback(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "multi.txt")
	src := "alpha = 1\r\nbeta = 2\r\ngamma = 3\r\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewEditFileTool(root)
	_, err := tool.Execute(context.Background(), []byte(`{
		"path": "multi.txt",
		"edits": [
			{"old_text": "alpha = 1", "new_text": "alpha = 10"},
			{"old_text": "missing = 9", "new_text": "missing = 90"}
		]
	}`))
	if err == nil || !strings.Contains(err.Error(), "no changes written") {
		t.Fatalf("expected atomic rollback error, got %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != src {
		t.Fatalf("failed multi-edit modified file: %q", string(got))
	}

	out, err := tool.Execute(context.Background(), []byte(`{
		"path": "multi.txt",
		"edits": [
			{"old_text": "alpha = 1", "new_text": "alpha = 10"},
			{"old_text": "gamma = 3", "new_text": "gamma = 30"}
		]
	}`))
	if err != nil {
		t.Fatalf("multi-edit failed: %v", err)
	}
	if !strings.Contains(out, "2 edits") {
		t.Fatalf("unexpected output: %q", out)
	}
	got, _ = os.ReadFile(path)
	want := "alpha = 10\r\nbeta = 2\r\ngamma = 30\r\n"
	if string(got) != want {
		t.Fatalf("got %q, want %q", string(got), want)
	}
}

func TestReadFileAllAndInvalidOffset(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\ntwo\nthree"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := NewReadFileTool(root)
	all, err := tool.Execute(context.Background(), []byte(`{"path":"a.txt","offset":-1}`))
	if err != nil || all != "one\ntwo\nthree" {
		t.Fatalf("all = %q, error = %v", all, err)
	}
	if _, err := tool.Execute(context.Background(), []byte(`{"path":"a.txt","offset":-2}`)); err == nil {
		t.Fatal("negative offset was accepted")
	}
}

func TestGlobUsesSearchRootAndAllowsDoubleDotsInNames(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "a..go"), []byte("package sub"), 0o644); err != nil {
		t.Fatal(err)
	}
	output, err := NewGlobTool(root).Execute(context.Background(), []byte(`{"path":"sub","pattern":"*.go"}`))
	if err != nil || strings.TrimSpace(output) != "sub/a..go" {
		t.Fatalf("output = %q, error = %v", output, err)
	}
}

func TestWriteFileIsAtomicAndPreservesPermissions(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := NewWriteFileTool(root).Execute(context.Background(), []byte(`{"path":"a.txt","content":"new"}`))
	if err != nil || !strings.Contains(output, "Successfully wrote") {
		t.Fatalf("output = %q, error = %v", output, err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "new" {
		t.Fatalf("content = %q, error = %v", content, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, error = %v", info.Mode(), err)
	}
}

func TestSearchSkipsIgnoredDirsAndLockFileReclaimsEntries(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{".venv", "__pycache__", "dist", "src"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, dir, "hit.txt"), []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := NewGrepTool(root).Execute(context.Background(), []byte(`{"pattern":"needle"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "src/hit.txt") || strings.Contains(out, ".venv") || strings.Contains(out, "__pycache__") || strings.Contains(out, "dist") {
		t.Fatalf("unexpected grep output:\n%s", out)
	}

	key := filepath.Join(root, "lock-target")
	unlock := lockFile(key)
	unlock()
	fileLocksMu.Lock()
	_, stillPresent := fileLocks[key]
	fileLocksMu.Unlock()
	if stillPresent {
		t.Fatal("lockFile entry was not reclaimed after last unlock")
	}
}

func TestBashReturnsErrorOnNonZeroExitAndTimeoutAndBoundsOutput(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(NewBashTool(root, BashOptions{Timeout: 5 * time.Second, MaxOutputBytes: 64}))

	res := reg.Execute(context.Background(), ToolCall{
		ID:        "c1",
		Name:      "bash",
		Arguments: []byte(`{"command":"echo fail-msg && exit 7"}`),
	})
	if !res.IsError {
		t.Fatalf("expected IsError=true on non-zero exit, got %#v", res)
	}
	if !strings.Contains(res.Output, "fail-msg") || !strings.Contains(res.Output, "[exit code 7]") {
		t.Fatalf("unexpected non-zero output: %q", res.Output)
	}

	timeoutRes := reg.Execute(context.Background(), ToolCall{
		ID:        "c2",
		Name:      "bash",
		Arguments: []byte(`{"command":"sleep 10","timeout_s":1}`),
	})
	if !timeoutRes.IsError || !strings.Contains(timeoutRes.Output, "[command timed out after 1s]") {
		t.Fatalf("unexpected timeout result: %#v", timeoutRes)
	}

	bigRes := reg.Execute(context.Background(), ToolCall{
		ID:        "c3",
		Name:      "bash",
		Arguments: []byte(`{"command":"printf '%0200d' 1"}`),
	})
	if bigRes.IsError {
		t.Fatalf("expected success for bounded output, got %#v", bigRes)
	}
	if !strings.HasPrefix(bigRes.Output, "\n\n[truncated] ") || len(bigRes.Output) > 100 {
		t.Fatalf("output not bounded properly: len=%d out=%q", len(bigRes.Output), bigRes.Output)
	}
}

func hasHan(text string) bool {
	for _, r := range text {
		if r >= '\u4e00' && r <= '\u9fff' {
			return true
		}
	}
	return false
}

type stubTool string

func (s stubTool) Name() string     { return string(s) }
func (s stubTool) Definition() Tool { return Tool{Name: string(s)} }
func (s stubTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "", nil
}
