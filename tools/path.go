package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"
)

type refMutex struct {
	mu   sync.Mutex
	refs int
}

var (
	fileLocksMu sync.Mutex
	fileLocks   = map[string]*refMutex{}
)

func lockFile(path string) func() {
	fileLocksMu.Lock()
	entry := fileLocks[path]
	if entry == nil {
		entry = &refMutex{}
		fileLocks[path] = entry
	}
	entry.refs++
	fileLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		fileLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(fileLocks, path)
		}
		fileLocksMu.Unlock()
	}
}

func writeFileAtomic(path string, data []byte) error {
	if _, err := resolvePath(filepath.Dir(path), filepath.Base(path)); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	name := temporary.Name()
	defer os.Remove(name)
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("sync temporary file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary file: %w", err)
	}
	if err := os.Chmod(name, mode); err != nil {
		return fmt.Errorf("preserve file permissions: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		if runtime.GOOS != "windows" || os.IsNotExist(err) {
			return fmt.Errorf("replace file: %w", err)
		}
		backup := path + ".backup"
		_ = os.Remove(backup)
		if err := os.Rename(path, backup); err != nil {
			return fmt.Errorf("prepare file replacement: %w", err)
		}
		if err := os.Rename(name, path); err != nil {
			_ = os.Rename(backup, path)
			return fmt.Errorf("replace file: %w", err)
		}
		_ = os.Remove(backup)
	}
	return nil
}

func resolvePath(workDir, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("path is empty")
	}
	root, err := canonicalDir(workDir)
	if err != nil {
		return "", err
	}
	target := raw
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	target, err = canonicalPath(target)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside the workspace", raw)
	}
	return target, nil
}

func canonicalDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("work dir is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", abs)
	}
	return resolveExisting(abs)
}

func canonicalPath(path string) (string, error) {
	path = filepath.Clean(path)
	if _, err := os.Lstat(path); err == nil {
		return resolveExisting(path)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	parent, base := filepath.Split(path)
	parent = filepath.Clean(parent)
	if parent == path || base == "" {
		return "", fmt.Errorf("path %s does not exist", path)
	}
	resolvedParent, err := canonicalPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolvedParent, base), nil
}

func resolveExisting(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", err
		}
		return filepath.Abs(filepath.Clean(path))
	}
	return filepath.Abs(resolved)
}

func limitText(text string, max int, tail bool) string {
	if max <= 0 || len(text) <= max {
		return text
	}
	const marker = "\n\n[truncated]\n\n"
	budget := max - len(marker)
	if budget < 1 {
		budget = 1
	}
	if !tail {
		cut := budget
		for cut > 0 && !utf8.ValidString(text[:cut]) {
			cut--
		}
		if cut == 0 {
			cut = 1
		}
		return text[:cut] + marker
	}
	start := len(text) - budget
	if start < 0 {
		start = 0
	}
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return marker + text[start:]
}
