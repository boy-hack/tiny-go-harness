package dag

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/boy-hack/tiny-go-harness/tools"
)

// toolContext carries the store and the per-phase write policy shared by every
// graph tool. The runner updates it before each phase; tools read it per call.
type toolContext struct {
	store *Store

	mu              sync.RWMutex
	allowAddSubGoal bool
	allowBoard      bool
	allowProveEnd   bool
	currentID       string

	judge    Judge
	goal     string
	expected string
	workDir  string
}

func newToolContext(store *Store) *toolContext {
	return &toolContext{store: store}
}

func (t *toolContext) setPolicy(allowAddSubGoal, allowBoard, allowProveEnd bool, currentID string) {
	t.mu.Lock()
	t.allowAddSubGoal = allowAddSubGoal
	t.allowBoard = allowBoard
	t.allowProveEnd = allowProveEnd
	t.currentID = currentID
	t.mu.Unlock()
}

func (t *toolContext) setVerify(judge Judge, goal, expected, workDir string) {
	t.mu.Lock()
	t.judge = judge
	t.goal = goal
	t.expected = expected
	t.workDir = workDir
	t.mu.Unlock()
}

func (t *toolContext) policy() (allowAddSubGoal, allowBoard, allowProveEnd bool, currentID string) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.allowAddSubGoal, t.allowBoard, t.allowProveEnd, t.currentID
}

// NewGraphTools registers every graph-writing tool against one store and
// returns the shared policy handle used to configure phase permissions.
func NewGraphTools(store *Store) ([]tools.BaseTool, *toolContext) {
	ctx := newToolContext(store)
	list := []tools.BaseTool{
		&recordFactTool{ctx},
		&updateFactTool{ctx},
		&reportFindingTool{ctx},
		&addSubGoalTool{ctx},
		&addIntentTool{ctx},
		&completeIntentTool{ctx},
		&proveEndTool{ctx},
		&listOpenIntentsTool{ctx},
		&setPriorityTool{ctx},
		&abandonIntentTool{ctx},
	}
	return list, ctx
}

func jsonResult(v map[string]any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return string(data)
}

func requireID(raw, label string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "", fmt.Errorf("%s is required", label)
	}
	return id, nil
}

// resolveNodeID resolves a node reference. It accepts exact local ids plus the
// semantic names "begin", "bootstrap"/"boot", "goal", and "end", which models
// prefer over the generated n-prefixed ids.
func (t *toolContext) resolveNodeID(raw, label string) (string, error) {
	id, err := requireID(raw, label)
	if err != nil {
		return "", err
	}
	if t.store.GetNode(id) != nil {
		return id, nil
	}
	switch strings.ToLower(id) {
	case "begin":
		if n := t.store.GetBeginNode(); n != nil {
			return n.LocalID, nil
		}
	case "bootstrap", "boot":
		if nodes := t.store.GetByKind(KindBootstrap); len(nodes) > 0 {
			return nodes[0].LocalID, nil
		}
	case "goal":
		if nodes := t.store.GetGoalNodes(); len(nodes) > 0 {
			return nodes[0].LocalID, nil
		}
	case "end":
		if n := t.store.GetEndNode(); n != nil {
			return n.LocalID, nil
		}
	}
	return "", fmt.Errorf("%s %s does not exist", label, id)
}

// requireWorkParent validates an intent_id used as a fact/finding parent: it
// must exist and must not be begin/end.
func (t *toolContext) requireWorkParent(raw string) (string, error) {
	id, err := t.resolveNodeID(raw, "intent_id")
	if err != nil {
		return "", err
	}
	n := t.store.GetNode(id)
	if n == nil {
		return "", fmt.Errorf("intent %s does not exist", id)
	}
	if n.Kind == KindBegin || n.Kind == KindEnd {
		return "", fmt.Errorf("intent_id cannot be begin or end; use a bootstrap, subgoal, intent, or finding id")
	}
	return id, nil
}

type recordFactTool struct{ ctx *toolContext }

func (t *recordFactTool) Name() string { return "record_fact" }
func (t *recordFactTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Record a structured fact yielded by the current work. Facts are evidence, not steps.",
		Parameters: tools.ObjectSchema([]string{"summary", "intent_id"}, map[string]tools.Schema{
			"summary":         tools.StringSchema("What was confirmed"),
			"detail":          tools.StringSchema("Supporting detail"),
			"intent_id":       tools.StringSchema("Current work node id (required)"),
			"category":        tools.EnumSchema("Fact category", FactObservation, FactConstraint, FactHypothesis, FactExclusion, FactArtifact, FactOther),
			"key":             tools.StringSchema("Stable dedup key"),
			"target":          tools.StringSchema("Subject, file path, or resource"),
			"exclusion_scope": tools.EnumSchema("For exclusions only", "variant", "path"),
			"variant":         tools.StringSchema("Approach or variant tried"),
		}),
	}
}

type recordFactArgs struct {
	Summary        string `json:"summary"`
	Detail         string `json:"detail"`
	IntentID       string `json:"intent_id"`
	Category       string `json:"category"`
	Key            string `json:"key"`
	Target         string `json:"target"`
	ExclusionScope string `json:"exclusion_scope"`
	Variant        string `json:"variant"`
}

func (t *recordFactTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var in recordFactArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Summary) == "" {
		return "", fmt.Errorf("summary is required")
	}
	parentID, err := t.ctx.requireWorkParent(in.IntentID)
	if err != nil {
		return "", err
	}
	data := FactData{
		Summary: in.Summary, Detail: in.Detail, Category: in.Category,
		Key: in.Key, Target: in.Target, ExclusionScope: in.ExclusionScope,
		Variant: in.Variant,
	}
	if t.ctx.store.HasDuplicateFact(data) {
		return jsonResult(map[string]any{"ok": true, "skipped": "duplicate"}), nil
	}
	n := t.ctx.store.AddFactData(data, parentID)
	return jsonResult(map[string]any{"ok": true, "id": n.LocalID, "category": NormalizeFactCategory(data.Category)}), nil
}

type updateFactTool struct{ ctx *toolContext }

func (t *updateFactTool) Name() string { return "update_fact" }
func (t *updateFactTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Correct or invalidate a previously recorded fact. Invalidated facts stop being injected.",
		Parameters: tools.ObjectSchema([]string{"fact_id", "intent_id", "reason"}, map[string]tools.Schema{
			"fact_id":    tools.StringSchema("Fact node id to update"),
			"intent_id":  tools.StringSchema("Current work node id"),
			"summary":    tools.StringSchema("Replacement summary"),
			"detail":     tools.StringSchema("Replacement detail"),
			"reason":     tools.StringSchema("Why the fact is corrected or invalidated"),
			"invalidate": tools.Schema{Type: "boolean", Description: "Set true to invalidate the fact"},
		}),
	}
}

type updateFactArgs struct {
	FactID     string `json:"fact_id"`
	IntentID   string `json:"intent_id"`
	Summary    string `json:"summary"`
	Detail     string `json:"detail"`
	Reason     string `json:"reason"`
	Invalidate bool   `json:"invalidate"`
}

func (t *updateFactTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var in updateFactArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if _, err := requireID(in.FactID, "fact_id"); err != nil {
		return "", err
	}
	byID, err := t.ctx.requireWorkParent(in.IntentID)
	if err != nil {
		return "", err
	}
	n, err := t.ctx.store.UpdateFact(in.FactID, in.Summary, in.Detail, in.Reason, byID, in.Invalidate)
	if err != nil {
		return "", err
	}
	return jsonResult(map[string]any{"ok": true, "id": n.LocalID, "state": n.State}), nil
}

type reportFindingTool struct{ ctx *toolContext }

func (t *reportFindingTool) Name() string { return "report_finding" }
func (t *reportFindingTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Report a reproducible finding with evidence. The final result goes into a finding.",
		Parameters: tools.ObjectSchema([]string{"summary", "evidence", "intent_id"}, map[string]tools.Schema{
			"category":  tools.StringSchema("Finding category"),
			"kind":      tools.StringSchema("Finding kind or classification"),
			"summary":   tools.StringSchema("Short summary"),
			"evidence":  tools.StringSchema("Reproducible evidence"),
			"intent_id": tools.StringSchema("Current work node id (required)"),
		}),
	}
}

type reportFindingArgs struct {
	Category string `json:"category"`
	Kind     string `json:"kind"`
	Summary  string `json:"summary"`
	Evidence string `json:"evidence"`
	IntentID string `json:"intent_id"`
}

func (t *reportFindingTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var in reportFindingArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Summary) == "" || strings.TrimSpace(in.Evidence) == "" {
		return "", fmt.Errorf("summary and evidence are required")
	}
	parentID, err := t.ctx.requireWorkParent(in.IntentID)
	if err != nil {
		return "", err
	}
	n := t.ctx.store.AddFinding(FindingData{
		Category: in.Category, Kind: in.Kind,
		Summary: in.Summary, Evidence: in.Evidence,
	}, parentID)
	return jsonResult(map[string]any{"ok": true, "id": n.LocalID}), nil
}

type addSubGoalTool struct{ ctx *toolContext }

func (t *addSubGoalTool) Name() string { return "add_subgoal" }
func (t *addSubGoalTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Propose a decidable small goal. Executable; Execute claims it next.",
		Parameters: tools.ObjectSchema([]string{"summary", "intent_id"}, map[string]tools.Schema{
			"summary":   tools.StringSchema("Decidable small goal"),
			"detail":    tools.StringSchema("Acceptance detail"),
			"intent_id": tools.StringSchema("Parent node id: begin, bootstrap, or an existing Sub Goal"),
			"priority":  tools.IntegerSchema("Priority 1-10"),
		}),
	}
}

type addSubGoalArgs struct {
	Summary  string `json:"summary"`
	Detail   string `json:"detail"`
	IntentID string `json:"intent_id"`
	Priority int    `json:"priority"`
}

func (t *addSubGoalTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	allow, _, _, _ := t.ctx.policy()
	if !allow {
		return "", fmt.Errorf("add_subgoal is not allowed in the current phase")
	}
	var in addSubGoalArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	parentID, err := t.ctx.resolveNodeID(in.IntentID, "intent_id")
	if err != nil {
		return "", err
	}
	parent := t.ctx.store.GetNode(parentID)
	if parent == nil {
		return "", fmt.Errorf("parent node %s does not exist", parentID)
	}
	if parent.Kind != KindBegin && parent.Kind != KindSubGoal && parent.Kind != KindBootstrap {
		return "", fmt.Errorf("add_subgoal parent must be begin, bootstrap, or an existing subgoal")
	}
	n, err := t.ctx.store.AddSubGoal(in.Summary, in.Detail, parentID, OriginForAddSubGoal(t.ctx.store, parent), in.Priority)
	if err != nil {
		return "", err
	}
	return jsonResult(map[string]any{"ok": true, "id": n.LocalID}), nil
}

type addIntentTool struct{ ctx *toolContext }

func (t *addIntentTool) Name() string { return "add_intent" }
func (t *addIntentTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Record a means/intent under a node. Not claimable by Execute.",
		Parameters: tools.ObjectSchema([]string{"summary", "intent_id"}, map[string]tools.Schema{
			"summary":   tools.StringSchema("Means description"),
			"rationale": tools.StringSchema("Why this means"),
			"intent_id": tools.StringSchema("Parent node id"),
			"priority":  tools.IntegerSchema("Priority 1-10"),
		}),
	}
}

type addIntentArgs struct {
	Summary   string `json:"summary"`
	Rationale string `json:"rationale"`
	IntentID  string `json:"intent_id"`
	Priority  int    `json:"priority"`
}

func (t *addIntentTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	allow, _, _, _ := t.ctx.policy()
	if !allow {
		return "", fmt.Errorf("add_intent is not allowed in the current phase")
	}
	var in addIntentArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	parentID, err := t.ctx.resolveNodeID(in.IntentID, "intent_id")
	if err != nil {
		return "", err
	}
	parent := t.ctx.store.GetNode(parentID)
	if parent == nil {
		return "", fmt.Errorf("parent intent %s does not exist", parentID)
	}
	if (parent.Kind == KindBootstrap || parent.Kind == KindIntent || parent.Kind == KindSubGoal) &&
		t.ctx.store.CountOpenChildren(parentID) >= MaxOpenChildrenPerParent {
		return "", fmt.Errorf("parent %s already has %d open children (limit reached)", parentID, MaxOpenChildrenPerParent)
	}
	if strings.TrimSpace(in.Summary) == "" {
		return "", fmt.Errorf("summary is required")
	}
	node := t.ctx.store.AddIntent(in.Summary, in.Rationale, parentID, "execute", in.Priority)
	return jsonResult(map[string]any{"ok": true, "id": node.LocalID}), nil
}

type completeIntentTool struct{ ctx *toolContext }

func (t *completeIntentTool) Name() string { return "complete_intent" }
func (t *completeIntentTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "End the current node (done, blocked, or error) with an optional note.",
		Parameters: tools.ObjectSchema([]string{"intent_id"}, map[string]tools.Schema{
			"intent_id": tools.StringSchema("Current work node id"),
			"state":     tools.EnumSchema("Terminal state", "done", "blocked", "error"),
			"note":      tools.StringSchema("Completion note"),
		}),
	}
}

type completeIntentArgs struct {
	IntentID string `json:"intent_id"`
	State    string `json:"state"`
	Note     string `json:"note"`
}

func (t *completeIntentTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var in completeIntentArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	id, err := t.ctx.completeTargetID(in.IntentID)
	if err != nil {
		return "", err
	}
	_, _, _, current := t.ctx.policy()
	if current != "" && id != current {
		return "", fmt.Errorf("complete_intent can only conclude current node %s", current)
	}
	n := t.ctx.store.GetNode(id)
	if n == nil {
		return "", fmt.Errorf("node %s does not exist", id)
	}
	if !IsExecutableKind(n.Kind) {
		return "", fmt.Errorf("node %s is not executable and cannot be completed", id)
	}
	state := strings.TrimSpace(in.State)
	if state == "" {
		state = StateDone
	}
	if state != StateDone && state != StateBlocked && state != StateError {
		return "", fmt.Errorf("state must be done, blocked, or error")
	}
	t.ctx.store.ConcludeIntent(id, state, in.Note)
	return jsonResult(map[string]any{"ok": true, "intent_id": id, "state": state}), nil
}

func (t *toolContext) completeTargetID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "", "self", "current", "me":
		_, _, _, current := t.policy()
		if current == "" {
			return "", fmt.Errorf("intent_id is required")
		}
		return current, nil
	}
	id, err := t.resolveNodeID(trimmed, "intent_id")
	if err == nil {
		return id, nil
	}
	_, _, _, current := t.policy()
	if current != "" {
		if n := t.store.GetNode(current); n != nil && strings.EqualFold(string(n.Kind), trimmed) {
			return current, nil
		}
	}
	return "", err
}

type proveEndTool struct{ ctx *toolContext }

func (t *proveEndTool) Name() string { return "prove_end" }
func (t *proveEndTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Prove the goal with a finding id. This is the only way a run succeeds.",
		Parameters: tools.ObjectSchema([]string{"intent_id"}, map[string]tools.Schema{
			"reason":    tools.StringSchema("Why the finding proves the goal"),
			"intent_id": tools.StringSchema("Finding node id (required)"),
		}),
	}
}

type proveEndArgs struct {
	Reason   string `json:"reason"`
	IntentID string `json:"intent_id"`
}

func (t *proveEndTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	_, _, allow, _ := t.ctx.policy()
	if !allow {
		return "", fmt.Errorf("prove_end is not allowed in the current phase")
	}
	var in proveEndArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	id, err := requireID(in.IntentID, "intent_id")
	if err != nil {
		return "", err
	}
	ref := t.ctx.store.GetNode(id)
	if ref == nil {
		return "", fmt.Errorf("node %s does not exist", id)
	}
	if ref.Kind != KindFinding {
		return "", fmt.Errorf("prove_end intent_id must reference a finding node")
	}
	t.ctx.mu.RLock()
	judge := t.ctx.judge
	goal := t.ctx.goal
	expected := t.ctx.expected
	workDir := t.ctx.workDir
	t.ctx.mu.RUnlock()
	if judge != nil {
		ok, evidence, err := judge.Prove(ctx, ProveContext{
			Goal:            goal,
			Expected:        expected,
			WorkDir:         workDir,
			FindingSummary:  ref.Summary,
			FindingEvidence: ref.Detail,
			GraphSummary:    t.ctx.store.DumpSummary(),
		})
		if err != nil {
			return "", fmt.Errorf("prove_end verification error: %w", err)
		}
		if !ok {
			if strings.TrimSpace(evidence) == "" {
				evidence = "verification failed"
			}
			return "", fmt.Errorf("prove_end verification rejected: %s", evidence)
		}
	}
	sources := []*Node{ref}
	for _, g := range t.ctx.store.GetGoalNodes() {
		t.ctx.store.MarkGoalDone(g.LocalID)
		AddProvesEdges(t.ctx.store, sources, g)
	}
	if end := t.ctx.store.GetEndNode(); end != nil {
		AddProvesEdges(t.ctx.store, sources, end)
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "prove_end: goal proved"
	}
	FinalizeSuccess(t.ctx.store, reason)
	return jsonResult(map[string]any{"ok": true, "goal_met": true}), nil
}

type listOpenIntentsTool struct{ ctx *toolContext }

func (t *listOpenIntentsTool) Name() string { return "list_open_intents" }
func (t *listOpenIntentsTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "List currently open executable nodes with id, summary, and priority.",
		Parameters:  tools.ObjectSchema(nil, nil),
	}
}

func (t *listOpenIntentsTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	open := t.ctx.store.ListOpenIntents()
	items := make([]map[string]any, 0, len(open))
	for _, n := range open {
		items = append(items, map[string]any{"id": n.LocalID, "summary": n.Summary, "priority": n.Priority})
	}
	return jsonResult(map[string]any{"ok": true, "intents": items}), nil
}

type setPriorityTool struct{ ctx *toolContext }

func (t *setPriorityTool) Name() string { return "set_priority" }
func (t *setPriorityTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Reorder an open/running Sub Goal or intent (Decide only).",
		Parameters: tools.ObjectSchema([]string{"intent_id", "priority"}, map[string]tools.Schema{
			"intent_id": tools.StringSchema("Target node id"),
			"priority":  tools.IntegerSchema("Priority 1-10"),
		}),
	}
}

type setPriorityArgs struct {
	IntentID string `json:"intent_id"`
	Priority int    `json:"priority"`
}

func (t *setPriorityTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	_, allow, _, _ := t.ctx.policy()
	if !allow {
		return "", fmt.Errorf("set_priority is only allowed in the Decide phase")
	}
	var in setPriorityArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	id, err := requireID(in.IntentID, "intent_id")
	if err != nil {
		return "", err
	}
	if err := t.ctx.store.SetPriority(id, in.Priority); err != nil {
		return "", err
	}
	return jsonResult(map[string]any{"ok": true, "intent_id": id, "priority": in.Priority}), nil
}

type abandonIntentTool struct{ ctx *toolContext }

func (t *abandonIntentTool) Name() string { return "abandon_intent" }
func (t *abandonIntentTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Abandon an open/running Sub Goal or intent with a reason (Decide only).",
		Parameters: tools.ObjectSchema([]string{"intent_id", "reason"}, map[string]tools.Schema{
			"intent_id": tools.StringSchema("Target node id"),
			"reason":    tools.StringSchema("Why it is abandoned"),
		}),
	}
}

type abandonIntentArgs struct {
	IntentID string `json:"intent_id"`
	Reason   string `json:"reason"`
}

func (t *abandonIntentTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	_, allow, _, _ := t.ctx.policy()
	if !allow {
		return "", fmt.Errorf("abandon_intent is only allowed in the Decide phase")
	}
	var in abandonIntentArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	id, err := requireID(in.IntentID, "intent_id")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(in.Reason) == "" {
		return "", fmt.Errorf("reason is required")
	}
	if err := t.ctx.store.AbandonIntent(id, in.Reason); err != nil {
		return "", err
	}
	return jsonResult(map[string]any{"ok": true, "intent_id": id}), nil
}
