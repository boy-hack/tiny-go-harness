package harness

import (
	"strings"
	"testing"
)

func TestRecoveryHintKeepsErrorText(t *testing.T) {
	got := recoveryHint("edit_file", "old_text not found: use read_file")
	if !strings.Contains(got, "old_text not found") || !strings.Contains(got, "[recovery hint]") {
		t.Fatalf("hint = %s", got)
	}
	again := recoveryHint("edit_file", got)
	if again != got {
		t.Fatal("hint was added twice")
	}
	if recoveryHint("bash", "ok") != "ok" {
		t.Fatal("success changed")
	}
	timeout := recoveryHint("bash", "partial\n\n[command timed out after 30s]")
	if !strings.Contains(timeout, "do not retry with identical arguments") {
		t.Fatalf("timeout = %s", timeout)
	}
}
