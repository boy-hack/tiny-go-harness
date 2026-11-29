package harness

import "strings"

func recoveryHint(toolName, output string) string {
	hint := ""
	switch toolName {
	case "edit_file":
		switch {
		case strings.Contains(output, "old_text not found"):
			hint = "old_text does not match the current file. Read it again with read_file, then edit using the exact current text."
		case strings.Contains(output, "old_text is not unique"):
			hint = "old_text matches multiple locations. Include adjacent lines so it identifies exactly one range."
		}
	case "read_file", "write_file", "grep", "glob", "ls":
		switch {
		case strings.Contains(output, "outside the workspace"):
			hint = "The path is outside the workspace. Use ls or glob to find the correct workspace-relative path."
		case strings.Contains(output, "does not exist"), strings.Contains(output, "no such file"):
			hint = "The path does not exist. Use ls or glob instead of guessing a path."
		}
	case "bash":
		if strings.Contains(output, "command timed out") {
			hint = "The command timed out. Narrow its scope or avoid a long-running command; do not retry with identical arguments."
		}
	}
	if hint == "" || strings.Contains(output, "[recovery hint]") {
		return output
	}
	return output + "\n\n[recovery hint]: " + hint
}
