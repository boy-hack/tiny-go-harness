package rsi

import (
	"strings"
	"testing"

	"github.com/boy-hack/tiny-go-harness/harness/dag"
)

func TestDefaultBookMatchesRoleTexts(t *testing.T) {
	got := DefaultBook().Render()
	want := dag.DefaultRoleTexts()
	if got != want {
		t.Fatalf("rendered book differs from dag defaults\n got bootstrap %q\nwant %q", got.Bootstrap, want.Bootstrap)
	}
}

func TestApplyAppendsOneShortSpan(t *testing.T) {
	book := DefaultBook()
	next, err := book.Apply(Patch{SpanID: "bootstrap.job", Op: "add", Text: "Run tests only in WorkDir."})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(next.Render().Bootstrap, "Run tests only in WorkDir.") {
		t.Fatal("patch was not applied to bootstrap.job")
	}
	if book.Render() != dag.DefaultRoleTexts() {
		t.Fatal("Apply mutated the parent book")
	}
}

func TestApplyRejectsLongOrMultiSpanPatch(t *testing.T) {
	book := DefaultBook()
	long := strings.Repeat("a", MaxPatchRunes+1)
	if _, err := book.Apply(Patch{SpanID: "bootstrap.job", Op: "add", Text: long}); err == nil {
		t.Fatal("expected a rune-limit error")
	}
	_, err := book.Apply(
		Patch{SpanID: "bootstrap.job", Op: "add", Text: "one"},
		Patch{SpanID: "execute.job", Op: "add", Text: "two"},
	)
	if err == nil {
		t.Fatal("expected a single-span error")
	}
}

func TestBookRoundTrip(t *testing.T) {
	path := t.TempDir() + "/book.yaml"
	book := DefaultBook()
	if _, err := book.Apply(Patch{SpanID: "decide.job", Op: "add", Text: "Answer none when nothing is worth testing."}); err != nil {
		t.Fatal(err)
	}
	patched, err := book.Apply(Patch{SpanID: "decide.job", Op: "add", Text: "Answer none when nothing is worth testing."})
	if err != nil {
		t.Fatal(err)
	}
	if err := patched.Write(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadBook(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Render() != patched.Render() {
		t.Fatal("yaml round trip changed role texts")
	}
}
