package compaction_test

import (
	"testing"

	"github.com/boy-hack/tiny-go-harness/compaction"
	_ "github.com/boy-hack/tiny-go-harness/compaction/boundary"
	_ "github.com/boy-hack/tiny-go-harness/compaction/elision"
	_ "github.com/boy-hack/tiny-go-harness/compaction/window"
)

func TestOpenSelectsAlgorithm(t *testing.T) {
	for _, kind := range []compaction.Kind{"", compaction.Window, compaction.Elision, compaction.Boundary} {
		algo, err := compaction.Open(kind)
		if err != nil {
			t.Fatal(kind, err)
		}
		want := string(kind)
		if want == "" {
			want = string(compaction.Window)
		}
		if algo.Name() != want {
			t.Fatalf("%s opened %s", kind, algo.Name())
		}
	}
	if _, err := compaction.Open("project-name"); err == nil {
		t.Fatal("unknown algorithm was accepted")
	}
}
