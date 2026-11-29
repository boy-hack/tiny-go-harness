package compaction

import (
	"fmt"
	"strings"
)

// Fields reads literal TOML assignments, including triple-quoted strings.
func Fields(text string) (map[string]string, error) {
	fields := map[string]string{}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, rest, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("prompt: invalid line %q", line)
		}
		key = strings.TrimSpace(key)
		rest = strings.TrimSpace(rest)
		switch {
		case strings.HasPrefix(rest, "'''"):
			var b strings.Builder
			if first := strings.TrimPrefix(rest, "'''"); first != "" {
				b.WriteString(first)
				b.WriteByte('\n')
			}
			closed := false
			for i+1 < len(lines) {
				i++
				if strings.TrimSpace(lines[i]) == "'''" {
					closed = true
					break
				}
				b.WriteString(lines[i])
				b.WriteByte('\n')
			}
			if !closed {
				return nil, fmt.Errorf("prompt: %s is not closed", key)
			}
			fields[key] = strings.TrimRight(b.String(), "\n")
		default:
			fields[key] = strings.Trim(rest, "\"")
		}
	}
	return fields, nil
}
