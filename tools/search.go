package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	defaultSearchLimit = 200
	maxSearchLimit     = 2000
	maxSearchFileBytes = 10 << 20
)

var ignoredSearchDirs = map[string]bool{
	".git":          true,
	"node_modules":  true,
	".venv":         true,
	"venv":          true,
	"__pycache__":   true,
	"dist":          true,
	"build":         true,
	"vendor":        true,
	".next":         true,
	"target":        true,
	".tox":          true,
	".mypy_cache":   true,
	".pytest_cache": true,
}

var errStopWalk = errors.New("stop walk")

type SearchOptions struct {
	MaxResults     int
	MaxOutputBytes int
}

type searchConfig struct {
	workDir        string
	maxResults     int
	maxOutputBytes int
}

func newSearchConfig(workDir string, options []SearchOptions) searchConfig {
	opts := SearchOptions{MaxResults: maxSearchLimit, MaxOutputBytes: maxOutputBytes}
	if len(options) > 0 {
		opts = options[0]
	}
	if opts.MaxResults <= 0 {
		opts.MaxResults = maxSearchLimit
	}
	if opts.MaxOutputBytes <= 0 {
		opts.MaxOutputBytes = maxOutputBytes
	}
	return searchConfig{workDir: workDir, maxResults: opts.MaxResults, maxOutputBytes: opts.MaxOutputBytes}
}

type GrepTool struct{ cfg searchConfig }

func NewGrepTool(workDir string, options ...SearchOptions) *GrepTool {
	return &GrepTool{cfg: newSearchConfig(workDir, options)}
}

func (t *GrepTool) Name() string { return "grep" }

func (t *GrepTool) Definition() Tool {
	return Tool{
		Name:        t.Name(),
		Description: "Search workspace text files with a Go regular expression. Returns file paths, line numbers, and matching lines.",
		Parameters: ObjectSchema([]string{"pattern"}, map[string]Schema{
			"pattern": StringSchema("Go regular expression to search for"),
			"path":    StringSchema("File or directory to search (default: workspace root)"),
			"limit":   IntegerSchema("Maximum number of matches (default: 100)"),
		}),
	}
}

type grepArgs struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path"`
	Limit   int    `json:"limit"`
}

func (t *GrepTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input grepArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("invalid grep arguments: %w", err)
	}
	expr, err := regexp.Compile(input.Pattern)
	if err != nil {
		return "", fmt.Errorf("invalid pattern: %w", err)
	}
	root, target, err := searchRoot(t.cfg.workDir, input.Path)
	if err != nil {
		return "", err
	}
	limit := capCount(input.Limit, 100, t.cfg.maxResults)
	var matches []string
	err = walkFiles(ctx, root, target, func(abs, rel string) error {
		lines, err := searchFile(abs, rel, expr, limit-len(matches))
		if err != nil {
			return err
		}
		matches = append(matches, lines...)
		if len(matches) >= limit {
			return errStopWalk
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStopWalk) {
		return "", err
	}
	if len(matches) == 0 {
		return "no matches", nil
	}
	text := strings.Join(matches, "\n")
	if len(matches) >= limit {
		text += fmt.Sprintf("\n\n[Showing %d matches. Use a more specific pattern or path to narrow the search.]", limit)
	}
	return limitText(text, t.cfg.maxOutputBytes, false), nil
}

type GlobTool struct{ cfg searchConfig }

func NewGlobTool(workDir string, options ...SearchOptions) *GlobTool {
	return &GlobTool{cfg: newSearchConfig(workDir, options)}
}

func (t *GlobTool) Name() string { return "glob" }

func (t *GlobTool) Definition() Tool {
	return Tool{
		Name:        t.Name(),
		Description: "Find workspace files by glob pattern. Supports *, ?, and **; returns workspace-relative paths.",
		Parameters: ObjectSchema([]string{"pattern"}, map[string]Schema{
			"pattern": StringSchema("Relative glob pattern, for example **/*.go"),
			"path":    StringSchema("Search root (default: workspace root)"),
			"limit":   IntegerSchema("Maximum number of files (default: 200)"),
		}),
	}
}

type globArgs struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path"`
	Limit   int    `json:"limit"`
}

func (t *GlobTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var input globArgs
	if err := json.Unmarshal(args, &input); err != nil {
		return "", fmt.Errorf("invalid glob arguments: %w", err)
	}
	pattern := filepath.ToSlash(strings.TrimSpace(input.Pattern))
	if pattern == "" || path.IsAbs(pattern) {
		return "", errors.New("pattern must be a relative glob")
	}
	for _, segment := range strings.Split(pattern, "/") {
		if segment == ".." {
			return "", errors.New("pattern must not contain parent path segments")
		}
	}
	if _, err := path.Match(strings.ReplaceAll(pattern, "**", "*"), ""); err != nil {
		return "", fmt.Errorf("invalid glob pattern: %w", err)
	}
	root, target, err := searchRoot(t.cfg.workDir, input.Path)
	if err != nil {
		return "", err
	}
	limit := capCount(input.Limit, defaultSearchLimit, t.cfg.maxResults)
	var found []string
	err = walkFiles(ctx, root, target, func(abs, rel string) error {
		candidate, err := filepath.Rel(target, abs)
		if err != nil {
			return err
		}
		if !globMatch(pattern, filepath.ToSlash(candidate)) {
			return nil
		}
		found = append(found, rel)
		if len(found) >= limit {
			return errStopWalk
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStopWalk) {
		return "", err
	}
	if len(found) == 0 {
		return "no matches", nil
	}
	sort.Strings(found)
	text := strings.Join(found, "\n")
	if len(found) >= limit {
		text += fmt.Sprintf("\n\n[Showing %d files. Narrow the pattern or path for more results.]", limit)
	}
	return limitText(text, t.cfg.maxOutputBytes, false), nil
}

type LsTool struct{ cfg searchConfig }

func NewLsTool(workDir string, options ...SearchOptions) *LsTool {
	return &LsTool{cfg: newSearchConfig(workDir, options)}
}

func (t *LsTool) Name() string { return "ls" }

func (t *LsTool) Definition() Tool {
	return Tool{
		Name:        t.Name(),
		Description: "List the immediate contents of a workspace directory, sorted by name. Directories end with /.",
		Parameters: ObjectSchema(nil, map[string]Schema{
			"path":  StringSchema("Directory to list (default: workspace root)"),
			"limit": IntegerSchema("Maximum number of entries (default: 200)"),
		}),
	}
}

type lsArgs struct {
	Path  string `json:"path"`
	Limit int    `json:"limit"`
}

func (t *LsTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var input lsArgs
	if len(bytes.TrimSpace(args)) > 0 {
		if err := json.Unmarshal(args, &input); err != nil {
			return "", fmt.Errorf("invalid ls arguments: %w", err)
		}
	}
	_, target, err := searchRoot(t.cfg.workDir, input.Path)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(target); err != nil {
		return "", err
	} else if !info.IsDir() {
		return "", errors.New("path is not a directory; use read_file for files")
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return "", err
	}
	limit := capCount(input.Limit, defaultSearchLimit, t.cfg.maxResults)
	var lines []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		lines = append(lines, name)
		if len(lines) >= limit {
			break
		}
	}
	if len(lines) == 0 {
		return "(empty directory)", nil
	}
	text := strings.Join(lines, "\n")
	if len(entries) > len(lines) {
		text += fmt.Sprintf("\n\n[showing %d of %d entries]", len(lines), len(entries))
	}
	return limitText(text, t.cfg.maxOutputBytes, false), nil
}

func searchRoot(workDir, raw string) (root, target string, err error) {
	root, err = canonicalDir(workDir)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(raw) == "" || raw == "." {
		return root, root, nil
	}
	target, err = resolvePath(workDir, raw)
	return root, target, err
}

func walkFiles(ctx context.Context, root, target string, visit func(abs, rel string) error) error {
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		rel, err := filepath.Rel(root, target)
		if err != nil {
			return err
		}
		return visit(target, filepath.ToSlash(rel))
	}
	err = filepath.WalkDir(target, func(abs string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrPermission) {
				return nil
			}
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if entry.IsDir() {
			if ignoredSearchDirs[entry.Name()] {
				return filepath.SkipDir
			}
			resolved, err := resolveExisting(abs)
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(root, resolved)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return err
		}
		return visit(abs, filepath.ToSlash(rel))
	})
	if errors.Is(err, errStopWalk) {
		return errStopWalk
	}
	return err
}

func searchFile(abs, rel string, expr *regexp.Regexp, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	file, err := os.Open(abs)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return nil, nil
		}
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	if info.Size() > maxSearchFileBytes {
		return nil, nil
	}
	probe := make([]byte, 8192)
	n, _ := file.Read(probe)
	if bytes.Contains(probe[:n], []byte{0}) {
		return nil, nil
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var out []string
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Text()
		if !expr.MatchString(line) {
			continue
		}
		line = limitText(line, 2000, false)
		out = append(out, fmt.Sprintf("%s:%d:%s", rel, lineNo, line))
		if len(out) >= limit {
			break
		}
	}
	return out, scanner.Err()
}

func capCount(requested, fallback, max int) int {
	if requested <= 0 {
		requested = fallback
	}
	if max > 0 && requested > max {
		return max
	}
	return requested
}

func globMatch(pattern, name string) bool {
	pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	name = filepath.ToSlash(name)
	if pattern == "**" {
		return true
	}
	if strings.HasPrefix(pattern, "**/") {
		rest := strings.TrimPrefix(pattern, "**/")
		if globMatch(rest, name) {
			return true
		}
		if i := strings.IndexByte(name, '/'); i >= 0 {
			return globMatch(pattern, name[i+1:])
		}
		return false
	}
	head, tail, nested := strings.Cut(pattern, "/")
	nhead, ntail, nnested := strings.Cut(name, "/")
	if head == "" || nhead == "" {
		return head == nhead && nested == nnested
	}
	ok, err := path.Match(head, nhead)
	if err != nil || !ok || nested != nnested {
		return false
	}
	if !nested {
		return true
	}
	return globMatch(tail, ntail)
}
