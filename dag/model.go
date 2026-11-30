// Package dag implements a directed-graph-of-agency run mode for the harness.
//
// The graph, not the conversation, is the source of truth: the planner and the
// workers mutate typed nodes and edges through graph tools, and the scheduler
// decides what to run next by reading graph state. A run only succeeds when the
// end node is proved by a finding, never when the model merely claims it is
// done.
package dag

import "time"

// NodeKind is the type of a graph node.
type NodeKind string

const (
	KindBegin     NodeKind = "begin"     // start node carrying the task goal
	KindGoal      NodeKind = "goal"      // legacy compatibility node
	KindIntent    NodeKind = "intent"    // non-claimable means record under a subgoal
	KindBootstrap NodeKind = "bootstrap" // initial exclusive claimable node
	KindSubGoal   NodeKind = "subgoal"   // decidable step claimed by Execute
	KindFact      NodeKind = "fact"      // confirmed observation or constraint
	KindFinding   NodeKind = "finding"   // key reproducible result or evidence
	KindEnd       NodeKind = "end"       // terminal goal node
	KindHint      NodeKind = "hint"      // planner summary note
)

// IsExecutableKind reports whether a node can be claimed and executed.
func IsExecutableKind(kind NodeKind) bool {
	return kind == KindSubGoal || kind == KindBootstrap
}

// EdgeRel is the type of a directed edge.
type EdgeRel string

const (
	RelSpawns      EdgeRel = "spawns"
	RelYields      EdgeRel = "yields"
	RelProves      EdgeRel = "proves"
	RelDerivedFrom EdgeRel = "derived_from"
)

// Node states shared by every kind.
const (
	StateOpen        = "open"
	StateRunning     = "running"
	StateDone        = "done"
	StateBlocked     = "blocked"
	StateError       = "error"
	StateSkipped     = "skipped"
	StateAbandoned   = "abandoned"
	StateInvalidated = "invalidated"
)

// Node is the unified node model. All kinds share Summary/Detail; kind-specific
// fields live in Extra.
type Node struct {
	LocalID     string                 `json:"local_id"`
	Kind        NodeKind               `json:"kind"`
	State       string                 `json:"state"`
	Origin      string                 `json:"origin"`
	Summary     string                 `json:"summary"`
	Detail      string                 `json:"detail,omitempty"`
	Extra       map[string]interface{} `json:"extra,omitempty"`
	Priority    int                    `json:"priority"`
	CreatedAt   time.Time              `json:"created_at"`
	CompletedAt *time.Time             `json:"completed_at,omitempty"`
}

// Edge is a directed edge between two node local IDs.
type Edge struct {
	Src string  `json:"src"`
	Dst string  `json:"dst"`
	Rel EdgeRel `json:"rel"`
}

// Fact categories stored in Node.Extra["category"].
const (
	FactObservation = "observation"
	FactConstraint  = "constraint"
	FactHypothesis  = "hypothesis"
	FactExclusion   = "exclusion"
	FactArtifact    = "artifact"
	FactOther       = "other"
)

// Exclusion scopes: only a variant is dead, or the whole path is dead.
const (
	ExclusionVariant = "variant"
	ExclusionPath    = "path"
)

// FactData is one structured fact written through record_fact.
type FactData struct {
	Summary        string `json:"summary"`
	Detail         string `json:"detail"`
	Category       string `json:"category,omitempty"`
	Key            string `json:"key,omitempty"`
	Target         string `json:"target,omitempty"`
	ExclusionScope string `json:"exclusion_scope,omitempty"`
	Variant        string `json:"variant,omitempty"`
}

// FindingData is one reproducible finding written through report_finding.
type FindingData struct {
	Category string `json:"category,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Summary  string `json:"summary"`
	Evidence string `json:"evidence"`
}

// IntentData is one intent or subgoal proposed by a planner.
type IntentData struct {
	Summary   string `json:"summary"`
	Rationale string `json:"rationale"`
	Priority  int    `json:"priority,omitempty"`
}
