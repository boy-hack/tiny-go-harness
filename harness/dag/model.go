// Package dag implements a directed-graph-of-agency run mode for the harness.
//
// The graph, not the conversation, is the source of truth. state is the
// semantic conclusion (open, done, failed). exec_state is the scheduler state
// (pending, running, paused, done, failed). A run succeeds only when prove_end
// marks the end node done during the review beat.
package dag

import "time"

// NodeKind is the type of a graph node.
type NodeKind string

const (
	KindBegin     NodeKind = "begin"     // task goal
	KindBootstrap NodeKind = "bootstrap" // first exclusive worker
	KindIntent    NodeKind = "intent"    // claimable hypothesis
	KindFact      NodeKind = "fact"      // confirmed observation
	KindFinding   NodeKind = "finding"   // reproducible result
	KindEnd       NodeKind = "end"       // terminal goal
	KindGoal      NodeKind = "goal"      // legacy compatibility node
	KindSubGoal   NodeKind = "subgoal"   // legacy alias loaded as intent
	KindHint      NodeKind = "hint"      // legacy planner note
)

// IsExecutableKind reports whether a node can be marked running.
// Intent and bootstrap are the only executable kinds.
func IsExecutableKind(kind NodeKind) bool {
	return kind == KindIntent || kind == KindBootstrap
}

// Semantic states. Paused work stays open; the scheduler reads exec_state.
const (
	StateOpen   = "open"
	StateDone   = "done"
	StateFailed = "failed"
)

// Execution states. Paused is open semantically and is not claimable until
// resume_intent sets exec_state back to pending.
const (
	ExecPending = "pending"
	ExecRunning = "running"
	ExecPaused  = "paused"
	ExecDone    = "done"
	ExecFailed  = "failed"
)

// IsValidConcludeState reports whether complete_intent may use st.
func IsValidConcludeState(st string) bool {
	return st == StateDone || st == StateFailed || st == ExecPaused
}

// EdgeRel is the type of a directed edge.
type EdgeRel string

const (
	RelSpawns      EdgeRel = "spawns"
	RelYields      EdgeRel = "yields"
	RelProves      EdgeRel = "proves"
	RelDerivedFrom EdgeRel = "derived_from"
)

// SessionPhase is the write gate for the current agent beat.
type SessionPhase string

const (
	SessionExploring  SessionPhase = "exploring"
	SessionConcluding SessionPhase = "concluding"
	SessionReviewing  SessionPhase = "reviewing"
	SessionDecide     SessionPhase = "decide"
)

const (
	RoleBootstrap = "bootstrap"
	RoleExecute   = "execute"
	RoleDecide    = "decide"
)

// Node is the unified node model.
type Node struct {
	LocalID     string                 `json:"local_id" yaml:"id"`
	Kind        NodeKind               `json:"kind" yaml:"kind"`
	State       string                 `json:"state" yaml:"state"`
	ExecState   string                 `json:"exec_state,omitempty" yaml:"exec_state,omitempty"`
	Origin      string                 `json:"origin,omitempty" yaml:"origin,omitempty"`
	Summary     string                 `json:"summary,omitempty" yaml:"summary,omitempty"`
	Detail      string                 `json:"detail,omitempty" yaml:"detail,omitempty"`
	Note        string                 `json:"note,omitempty" yaml:"note,omitempty"`
	Extra       map[string]interface{} `json:"extra,omitempty" yaml:"extra,omitempty"`
	Priority    int                    `json:"priority" yaml:"priority"`
	Depth       int                    `json:"depth" yaml:"depth"`
	CreatedAt   time.Time              `json:"created_at" yaml:"created_at"`
	CompletedAt *time.Time             `json:"completed_at,omitempty" yaml:"completed_at,omitempty"`
}

// Edge is a directed edge between two node local IDs.
type Edge struct {
	Src string  `json:"src" yaml:"from"`
	Dst string  `json:"dst" yaml:"to"`
	Rel EdgeRel `json:"rel" yaml:"rel"`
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

// IntentOpts is the required shape of a claimable hypothesis.
type IntentOpts struct {
	Acceptance string
	Falsifier  string
	Priority   int
	Note       string
	BasedOn    []string
}

// IntentData is one intent proposed by a planner helper.
type IntentData struct {
	Summary    string   `json:"summary"`
	Rationale  string   `json:"rationale"`
	Acceptance string   `json:"acceptance,omitempty"`
	Falsifier  string   `json:"falsifier,omitempty"`
	Note       string   `json:"note,omitempty"`
	BasedOn    []string `json:"based_on,omitempty"`
	Priority   int      `json:"priority,omitempty"`
}
