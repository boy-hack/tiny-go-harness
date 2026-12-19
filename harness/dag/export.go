package dag

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const (
	// GraphYAMLFile is the recoverable graph snapshot.
	GraphYAMLFile = "graph.yaml"
	// GraphMarkdownFile is the read-only board rendered from the snapshot.
	GraphMarkdownFile = "graph.md"
)

type graphDoc struct {
	Phase string     `yaml:"phase,omitempty"`
	Nodes []yamlNode `yaml:"nodes"`
	Edges []yamlEdge `yaml:"edges,omitempty"`
}

type yamlNode struct {
	ID          string                 `yaml:"id"`
	Kind        string                 `yaml:"kind"`
	State       string                 `yaml:"state"`
	ExecState   string                 `yaml:"exec_state,omitempty"`
	Origin      string                 `yaml:"origin,omitempty"`
	Summary     string                 `yaml:"summary,omitempty"`
	Detail      string                 `yaml:"detail,omitempty"`
	Note        string                 `yaml:"note,omitempty"`
	Extra       map[string]interface{} `yaml:"extra,omitempty"`
	Priority    int                    `yaml:"priority,omitempty"`
	Depth       int                    `yaml:"depth,omitempty"`
	CreatedAt   string                 `yaml:"created_at,omitempty"`
	CompletedAt string                 `yaml:"completed_at,omitempty"`
}

type yamlEdge struct {
	From string `yaml:"from"`
	To   string `yaml:"to"`
	Rel  string `yaml:"rel,omitempty"`
}

// WriteYAML atomically writes the recoverable snapshot.
func (s *Store) WriteYAML(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("graph dir is required")
	}
	data, err := s.exportYAML()
	if err != nil {
		return err
	}
	return atomicWrite(dir, GraphYAMLFile, data)
}

// WriteMarkdown atomically writes the read-only board.
func (s *Store) WriteMarkdown(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("graph dir is required")
	}
	return atomicWrite(dir, GraphMarkdownFile, []byte(s.RenderBoardMarkdown()))
}

func (s *Store) exportYAML() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	nodes, edges := s.snapshotLocked()
	doc := graphDoc{Nodes: make([]yamlNode, 0, len(nodes)), Edges: make([]yamlEdge, 0, len(edges))}
	for _, n := range nodes {
		yn := yamlNode{
			ID: n.LocalID, Kind: string(n.Kind), State: n.State, ExecState: n.ExecState,
			Origin: n.Origin, Summary: n.Summary, Detail: n.Detail, Note: n.Note,
			Extra: n.Extra, Priority: n.Priority, Depth: n.Depth,
		}
		if !n.CreatedAt.IsZero() {
			yn.CreatedAt = n.CreatedAt.Format(time.RFC3339Nano)
		}
		if n.CompletedAt != nil {
			yn.CompletedAt = n.CompletedAt.Format(time.RFC3339Nano)
		}
		doc.Nodes = append(doc.Nodes, yn)
	}
	for _, e := range edges {
		doc.Edges = append(doc.Edges, yamlEdge{From: e.Src, To: e.Dst, Rel: string(e.Rel)})
	}
	return yaml.Marshal(doc)
}

func (s *Store) snapshotLocked() ([]Node, []Edge) {
	ids := make([]string, 0, len(s.nodes))
	for id := range s.nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	nodes := make([]Node, 0, len(ids))
	for _, id := range ids {
		nodes = append(nodes, cloneNode(s.nodes[id]))
	}
	edges := make([]Edge, len(s.edges))
	copy(edges, s.edges)
	return nodes, edges
}

// LoadYAML replaces this store with the snapshot in dir. A node left
// exec_state=running is normalized to exec_failed. Legacy subgoal nodes become
// intents. The store pointer stays the same so tools keep their reference.
func (s *Store) LoadYAML(dir string) error {
	raw, err := os.ReadFile(filepath.Join(dir, GraphYAMLFile))
	if err != nil {
		return err
	}
	var doc graphDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if len(doc.Nodes) == 0 {
		return fmt.Errorf("graph.yaml contains no nodes")
	}
	nodes := make(map[string]*Node, len(doc.Nodes))
	var edges []Edge
	seq := 0
	for i, yn := range doc.Nodes {
		if yn.ID == "" {
			continue
		}
		kind := NodeKind(yn.Kind)
		if kind == KindSubGoal {
			kind = KindIntent
		}
		state := yn.State
		exec := yn.ExecState
		switch state {
		case "running", "blocked", "error":
			state = StateOpen
			if exec == "" {
				exec = ExecFailed
			}
		case "abandoned", "skipped":
			state = StateFailed
			if exec == "" {
				exec = ExecDone
			}
		case "invalidated":
			state = StateFailed
		}
		if IsExecutableKind(kind) && exec == ExecRunning {
			exec = ExecFailed
		}
		if exec == "" {
			if IsExecutableKind(kind) && state == StateOpen {
				exec = ExecPending
			} else {
				exec = ExecDone
			}
		}
		created := time.Now().Add(time.Duration(i) * time.Nanosecond)
		if parsed, err := time.Parse(time.RFC3339Nano, yn.CreatedAt); err == nil {
			created = parsed
		}
		n := &Node{
			LocalID: yn.ID, Kind: kind, State: state, ExecState: exec,
			Origin: yn.Origin, Summary: yn.Summary, Detail: yn.Detail, Note: yn.Note,
			Extra: yn.Extra, Priority: yn.Priority, Depth: yn.Depth, CreatedAt: created,
		}
		if yn.CompletedAt != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, yn.CompletedAt); err == nil {
				n.CompletedAt = &parsed
			}
		}
		nodes[n.LocalID] = n
		var idn int
		fmt.Sscanf(strings.TrimPrefix(n.LocalID, "n"), "%d", &idn)
		if idn > seq {
			seq = idn
		}
	}
	for _, e := range doc.Edges {
		if e.From == "" || e.To == "" {
			continue
		}
		rel := EdgeRel(e.Rel)
		if rel == "" {
			rel = RelSpawns
		}
		edges = append(edges, Edge{Src: e.From, Dst: e.To, Rel: rel})
	}
	s.mu.Lock()
	s.nodes = nodes
	s.edges = edges
	s.seq = seq
	s.mu.Unlock()
	s.notify()
	return nil
}

func atomicWrite(dir, name string, data []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".graph-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err = tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filepath.Join(dir, name))
}
