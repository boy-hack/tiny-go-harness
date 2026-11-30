package compaction

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

// Fields decodes top-level string fields from a TOML document.
func Fields(text string) (map[string]string, error) {
	var fields map[string]string
	if _, err := toml.Decode(text, &fields); err != nil {
		return nil, fmt.Errorf("prompt: %w", err)
	}
	for key, value := range fields {
		fields[key] = strings.TrimRight(value, "\r\n")
	}
	return fields, nil
}
