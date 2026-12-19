package dag

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// HTMLRenderer writes a self-contained task detail page. It implements Handler
// and is registered via Runner.AddHandler or Config.GenerateHTML: it rewrites
// the output file whenever the graph changes or a phase advances.
type HTMLRenderer struct {
	store *Store
	path  string
	mu    sync.Mutex
}

// NewHTMLRenderer creates a renderer for store writing to path.
func NewHTMLRenderer(store *Store, path string) *HTMLRenderer {
	return &HTMLRenderer{store: store, path: path}
}

// HandleEvent implements Handler.
func (r *HTMLRenderer) HandleEvent(ev Event) {
	var run RunState
	switch e := ev.(type) {
	case Seeded:
		run = e.Run
	case GraphUpdated:
		run = e.Run
	case PhaseStarted:
		run = e.Run
	case PhaseEnded:
		run = e.Run
	case RunEnd:
		run = e.Run
	default:
		return
	}
	if err := r.render(run); err != nil {
		run.Summary += " [html render error: " + err.Error() + "]"
		_ = r.render(run)
	}
}

func (r *HTMLRenderer) render(run RunState) error {
	nodes, edges := r.store.Snapshot()
	payload := struct {
		Run   RunState `json:"run"`
		Nodes []Node   `json:"nodes"`
		Edges []Edge   `json:"edges"`
	}{Run: run, Nodes: nodes, Edges: edges}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal graph: %w", err)
	}
	document := strings.Replace(pageTemplate, "__GRAPH_JSON__", string(data), 1)

	r.mu.Lock()
	defer r.mu.Unlock()
	if dir := filepath.Dir(r.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("mkdir: %w", err)
		}
	}
	if err := os.WriteFile(r.path, []byte(document), 0o644); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

// pageTemplate is the task detail page. The JSON payload replaces
// __GRAPH_JSON__. encoding/json escapes angle brackets, so the embedded
// object cannot close the script tag.
//
//go:embed page.html
var pageTemplate string
