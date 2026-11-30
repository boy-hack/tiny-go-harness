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
	KindBegin     NodeKind = "begin"     // 起点即目标
	KindGoal      NodeKind = "goal"      // 历史兼容，新图不再单独创建
	KindIntent    NodeKind = "intent"    // 手段记录，挂在 Sub Goal 下，不可领取
	KindBootstrap NodeKind = "bootstrap" // 开局第一棒，独占领取
	KindSubGoal   NodeKind = "subgoal"   // 当前步骤的目标，Execute 领取的对象
	KindFact      NodeKind = "fact"      // 事实
	KindFinding   NodeKind = "finding"   // 发现（关键成果/证据）
	KindEnd       NodeKind = "end"       // 全局终点
	KindHint      NodeKind = "hint"      // 规划自然语言结论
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
	FactAsset       = "asset"
	FactEndpoint    = "endpoint"
	FactCredential  = "credential"
	FactExclusion   = "exclusion"
	FactFingerprint = "fingerprint"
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
	Vulnclass string `json:"vulnclass"`
	Severity  string `json:"severity"`
	Summary   string `json:"summary"`
	Evidence  string `json:"evidence"`
}

// IntentData is one intent or subgoal proposed by a planner.
type IntentData struct {
	Summary   string `json:"summary"`
	Rationale string `json:"rationale"`
	Priority  int    `json:"priority,omitempty"`
}
