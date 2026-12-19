package dag

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHTMLRendererWritesSnapshot(t *testing.T) {
	s := NewStore()
	begin := SeedBegin(s, "solve the task")
	SeedEnd(s, "expected")
	boot := SeedBootstrap(s, begin.LocalID)
	s.AddFact("fact one", "detail", boot.LocalID)

	dir := t.TempDir()
	path := filepath.Join(dir, "graph.html")
	r := NewHTMLRenderer(s, path)
	r.HandleEvent(GraphUpdated{Run: RunState{
		Goal: "solve the task", Phase: "bootstrap", Round: 1,
		CurrentID: boot.LocalID, Summary: s.DumpSummary(),
	}})

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"solve the task", "fact one", "graph-data", "begin", "bootstrap", "探索链路", "发现与事实"} {
		if !strings.Contains(text, want) {
			t.Fatalf("html missing %q", want)
		}
	}
}
