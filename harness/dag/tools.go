package dag

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/boy-hack/tiny-go-harness/tools"
)

// toolContext carries the store and the current beat. The runner updates it
// before each beat; tools read it on every call.
type toolContext struct {
	store *Store

	mu           sync.RWMutex
	role         string
	phase        SessionPhase
	currentID    string
	reviewReason string
	maxIntents   int

	judge    Judge
	goal     string
	expected string
	workDir  string
}

func newToolContext(store *Store) *toolContext {
	return &toolContext{store: store, maxIntents: MaxTotalIntentsDefault}
}

func (t *toolContext) setSession(role string, phase SessionPhase, currentID string) {
	t.mu.Lock()
	t.role = role
	t.phase = phase
	t.currentID = currentID
	t.mu.Unlock()
}

func (t *toolContext) resetReview() {
	t.mu.Lock()
	t.reviewReason = ""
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

func (t *toolContext) setMaxIntents(n int) {
	if n <= 0 {
		n = MaxTotalIntentsDefault
	}
	t.mu.Lock()
	t.maxIntents = n
	t.mu.Unlock()
}

func (t *toolContext) session() (role string, phase SessionPhase, currentID string) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.role, t.phase, t.currentID
}

func (t *toolContext) noteReview(reason string) {
	t.mu.Lock()
	t.reviewReason = strings.TrimSpace(reason)
	t.mu.Unlock()
}

func (t *toolContext) takeReview() (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	reason := t.reviewReason
	t.reviewReason = ""
	return reason, reason != ""
}

func (t *toolContext) peekReview() (string, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.reviewReason, t.reviewReason != ""
}

// NewGraphTools registers every graph-writing tool against one store.
func NewGraphTools(store *Store) ([]tools.BaseTool, *toolContext) {
	ctx := newToolContext(store)
	list := []tools.BaseTool{
		&recordFactTool{ctx},
		&updateFactTool{ctx},
		&reportFindingTool{ctx},
		&addIntentTool{ctx},
		&addSubGoalTool{ctx},
		&completeIntentTool{ctx},
		&proveEndTool{ctx},
		&requestReviewTool{ctx},
		&resumeIntentTool{ctx},
		&mergeFactsTool{ctx},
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

func (t *toolContext) allow(name string) error {
	role, phase, _ := t.session()
	switch name {
	case "report_finding":
		if role == RoleDecide || phase == SessionDecide || phase == SessionReviewing {
			return fmt.Errorf("report_finding is not available in this phase")
		}
	case "record_fact":
		if (role != RoleBootstrap && role != RoleExecute) || (phase != SessionExploring && phase != SessionConcluding) {
			return fmt.Errorf("record_fact is only available to Bootstrap and Execute while exploring or concluding")
		}
	case "update_fact":
		if phase == SessionConcluding && (role == RoleBootstrap || role == RoleExecute) {
			return nil
		}
		if role == RoleDecide || phase == SessionDecide {
			return nil
		}
		return fmt.Errorf("update_fact is not available in this phase")
	case "add_intent":
		if role == RoleExecute {
			return fmt.Errorf("add_intent is not available to Execute")
		}
		if phase == SessionExploring {
			return fmt.Errorf("add_intent is not available while exploring; write intents in the concluding phase")
		}
		if phase == SessionReviewing {
			return fmt.Errorf("add_intent is not available during review")
		}
		if role != RoleBootstrap && role != RoleDecide {
			return fmt.Errorf("add_intent is not available in this phase")
		}
	case "complete_intent":
		if role != RoleExecute || phase != SessionConcluding {
			return fmt.Errorf("complete_intent is only available to Execute in the concluding phase")
		}
	case "merge_facts":
		if role == RoleDecide || phase == SessionDecide {
			return nil
		}
		if phase == SessionConcluding && (role == RoleBootstrap || role == RoleExecute) {
			return nil
		}
		return fmt.Errorf("merge_facts is only available while concluding or in Decide")
	case "abandon_intent", "resume_intent", "set_priority":
		if role != RoleDecide && phase != SessionDecide {
			return fmt.Errorf("%s is only available in the Decide phase", name)
		}
	case "request_review":
		if role != RoleBootstrap && role != RoleExecute {
			return fmt.Errorf("request_review is only available to Bootstrap and Execute")
		}
		if phase == SessionReviewing || phase == SessionDecide {
			return fmt.Errorf("request_review is not available in this phase")
		}
	case "prove_end":
		if phase != SessionReviewing {
			return fmt.Errorf("prove_end is only available in the review beat")
		}
	}
	return nil
}

func (t *toolContext) resolveNodeID(raw, label string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "", fmt.Errorf("%s is required", label)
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
	case "end":
		if n := t.store.GetEndNode(); n != nil {
			return n.LocalID, nil
		}
	}
	return "", fmt.Errorf("%s %s does not exist", label, id)
}

func (t *toolContext) boundParent(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "self" || raw == "current" || raw == "me" {
		_, _, current := t.session()
		if current == "" {
			return "", fmt.Errorf("current node is not bound")
		}
		raw = current
	}
	id, err := t.resolveNodeID(raw, "intent_id")
	if err != nil {
		return "", err
	}
	n := t.store.GetNode(id)
	if n == nil {
		return "", fmt.Errorf("intent %s does not exist", id)
	}
	if n.Kind == KindBegin || n.Kind == KindEnd {
		return "", fmt.Errorf("intent_id cannot be begin or end")
	}
	return id, nil
}

type recordFactTool struct{ ctx *toolContext }

func (t *recordFactTool) Name() string { return "record_fact" }
func (t *recordFactTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Record a confirmed fact immediately. Bootstrap and Execute may call this while exploring or concluding.",
		Parameters: tools.ObjectSchema([]string{"summary"}, map[string]tools.Schema{
			"summary":         tools.StringSchema("What was confirmed"),
			"detail":          tools.StringSchema("Supporting detail"),
			"intent_id":       tools.StringSchema("Bound node id. Defaults to the current node."),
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
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in recordFactArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Summary) == "" {
		return "", fmt.Errorf("summary is required")
	}
	parentID, err := t.ctx.boundParent(in.IntentID)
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
		Description: "Correct or invalidate a fact. Decide may only invalidate.",
		Parameters: tools.ObjectSchema([]string{"fact_id", "reason"}, map[string]tools.Schema{
			"fact_id":    tools.StringSchema("Fact node id"),
			"intent_id":  tools.StringSchema("Current node id. Defaults to the bound node."),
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
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in updateFactArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	role, _, _ := t.ctx.session()
	if role == RoleDecide && !in.Invalidate {
		return "", fmt.Errorf("Decide can only invalidate a fact")
	}
	if _, err := t.ctx.resolveNodeID(in.FactID, "fact_id"); err != nil {
		return "", err
	}
	byID := in.IntentID
	if role != RoleDecide {
		var err error
		byID, err = t.ctx.boundParent(in.IntentID)
		if err != nil {
			return "", err
		}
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
		Description: "Report a reproducible finding. Available during exploring and concluding.",
		Parameters: tools.ObjectSchema([]string{"summary", "evidence"}, map[string]tools.Schema{
			"category":  tools.StringSchema("Finding category"),
			"kind":      tools.StringSchema("Finding kind"),
			"summary":   tools.StringSchema("Short summary"),
			"evidence":  tools.StringSchema("Reproducible evidence"),
			"intent_id": tools.StringSchema("Bound node id. Defaults to the current node."),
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
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in reportFindingArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Summary) == "" || strings.TrimSpace(in.Evidence) == "" {
		return "", fmt.Errorf("summary and evidence are required")
	}
	parentID, err := t.ctx.boundParent(in.IntentID)
	if err != nil {
		return "", err
	}
	n := t.ctx.store.AddFinding(FindingData{
		Category: in.Category, Kind: in.Kind, Summary: in.Summary, Evidence: in.Evidence,
	}, parentID)
	return jsonResult(map[string]any{"ok": true, "id": n.LocalID}), nil
}

type addIntentTool struct{ ctx *toolContext }

func (t *addIntentTool) Name() string { return "add_intent" }
func (t *addIntentTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Add a testable intent. Requires detail, acceptance, falsifier, and priority 0-10. based_on must be valid fact ids.",
		Parameters: tools.ObjectSchema([]string{"detail", "acceptance", "falsifier", "priority"}, map[string]tools.Schema{
			"parent_id":  tools.StringSchema("Parent id: begin, bootstrap, or an intent"),
			"intent_id":  tools.StringSchema("Alias of parent_id"),
			"detail":     tools.StringSchema("Hypothesis"),
			"summary":    tools.StringSchema("Alias of detail"),
			"acceptance": tools.StringSchema("Observation that supports the hypothesis"),
			"falsifier":  tools.StringSchema("Observation that refutes the hypothesis"),
			"priority":   tools.IntegerSchema("Priority 0-10, higher runs first"),
			"note":       tools.StringSchema("Context for the next Execute"),
			"based_on":   tools.Schema{Type: "array", Description: "Fact ids that prompted this intent", Items: &tools.Schema{Type: "string", Description: "Fact id"}},
		}),
	}
}

type addIntentArgs struct {
	ParentID   string   `json:"parent_id"`
	IntentID   string   `json:"intent_id"`
	Detail     string   `json:"detail"`
	Summary    string   `json:"summary"`
	Acceptance string   `json:"acceptance"`
	Falsifier  string   `json:"falsifier"`
	Priority   *int     `json:"priority"`
	Note       string   `json:"note"`
	BasedOn    []string `json:"based_on"`
}

func (t *addIntentTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in addIntentArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	parentRaw := in.ParentID
	if strings.TrimSpace(parentRaw) == "" {
		parentRaw = in.IntentID
	}
	parentID, err := t.ctx.resolveNodeID(parentRaw, "parent_id")
	if err != nil {
		return "", err
	}
	parent := t.ctx.store.GetNode(parentID)
	if parent == nil {
		return "", fmt.Errorf("parent %s does not exist", parentID)
	}
	if t.ctx.store.CountOpenChildren(parentID) >= MaxOpenChildrenPerParent {
		return "", fmt.Errorf("parent %s already has %d open intents", parentID, MaxOpenChildrenPerParent)
	}
	t.ctx.mu.RLock()
	maxIntents := t.ctx.maxIntents
	t.ctx.mu.RUnlock()
	if t.ctx.store.CountIntents() >= maxIntents {
		return "", fmt.Errorf("intent budget of %d is exhausted", maxIntents)
	}
	detail := strings.TrimSpace(in.Detail)
	if detail == "" {
		detail = strings.TrimSpace(in.Summary)
	}
	if in.Priority == nil {
		return "", fmt.Errorf("priority is required and must be an integer from 0 to 10")
	}
	role, _, _ := t.ctx.session()
	origin := role
	if origin == "" {
		origin = "decide"
	}
	node, err := t.ctx.store.AddIntentWithOpts(detail, parentID, origin, IntentOpts{
		Acceptance: in.Acceptance,
		Falsifier:  in.Falsifier,
		Priority:   *in.Priority,
		Note:       in.Note,
		BasedOn:    in.BasedOn,
	})
	if err != nil {
		return "", err
	}
	return jsonResult(map[string]any{"ok": true, "id": node.LocalID, "priority": node.Priority, "depth": node.Depth}), nil
}

// addSubGoalTool remains registered so an old prompt gets a direct error.
type addSubGoalTool struct{ ctx *toolContext }

func (t *addSubGoalTool) Name() string { return "add_subgoal" }
func (t *addSubGoalTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Removed. Use add_intent with detail, acceptance, falsifier, and priority.",
		Parameters:  tools.ObjectSchema(nil, nil),
	}
}

func (t *addSubGoalTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "", fmt.Errorf("add_subgoal has been replaced by add_intent; pass detail, acceptance, falsifier, and priority")
}

type completeIntentTool struct{ ctx *toolContext }

func (t *completeIntentTool) Name() string { return "complete_intent" }
func (t *completeIntentTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Close the bound intent. state is done, failed, or paused. detail is required. Execute concluding beat only.",
		Parameters: tools.ObjectSchema([]string{"state", "detail"}, map[string]tools.Schema{
			"state":  tools.EnumSchema("done, failed, or paused", "done", "failed", "paused"),
			"detail": tools.StringSchema("Evidence, or the pause reason and the evidence that would resume it"),
			"note":   tools.StringSchema("Alias of detail"),
		}),
	}
}

type completeIntentArgs struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
	Note   string `json:"note"`
}

func (t *completeIntentTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in completeIntentArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	_, _, current := t.ctx.session()
	if current == "" {
		return "", fmt.Errorf("current node is not bound")
	}
	detail := strings.TrimSpace(in.Detail)
	if detail == "" {
		detail = strings.TrimSpace(in.Note)
	}
	if err := t.ctx.store.ConcludeIntentChecked(current, strings.TrimSpace(in.State), detail); err != nil {
		return "", err
	}
	return jsonResult(map[string]any{"ok": true, "intent_id": current, "state": in.State}), nil
}

type proveEndTool struct{ ctx *toolContext }

func (t *proveEndTool) Name() string { return "prove_end" }
func (t *proveEndTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Prove the goal during the review beat. reason is required.",
		Parameters: tools.ObjectSchema([]string{"reason"}, map[string]tools.Schema{
			"reason": tools.StringSchema("Why the expected result now holds"),
		}),
	}
}

type proveEndArgs struct {
	Reason string `json:"reason"`
}

func (t *proveEndTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in proveEndArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Reason) == "" {
		return "", fmt.Errorf("reason is required")
	}
	_, _, current := t.ctx.session()
	proof := t.ctx.store.GetNode(current)
	if proof == nil || !IsExecutableKind(proof.Kind) {
		return "", fmt.Errorf("review is not bound to an executable node")
	}
	finding := t.ctx.store.LatestFinding(current)
	t.ctx.mu.RLock()
	judge := t.ctx.judge
	goal := t.ctx.goal
	expected := t.ctx.expected
	workDir := t.ctx.workDir
	t.ctx.mu.RUnlock()
	summary, evidence := "", ""
	if finding != nil {
		summary, evidence = finding.Summary, finding.Detail
	}
	if judge != nil {
		ok, detail, err := judge.Prove(ctx, ProveContext{
			Goal: goal, Expected: expected, WorkDir: workDir,
			FindingSummary: summary, FindingEvidence: evidence,
			GraphSummary: t.ctx.store.DumpSummary(),
		})
		if err != nil {
			return "", fmt.Errorf("prove_end verification error: %w", err)
		}
		if !ok {
			if strings.TrimSpace(detail) == "" {
				detail = "verification failed"
			}
			return "", fmt.Errorf("prove_end verification rejected: %s", detail)
		}
	}
	sources := []*Node{proof}
	if finding != nil {
		sources = append(sources, finding)
	}
	if end := t.ctx.store.GetEndNode(); end != nil {
		AddProvesEdges(t.ctx.store, sources, end)
	}
	FinalizeSuccess(t.ctx.store, strings.TrimSpace(in.Reason))
	return jsonResult(map[string]any{"ok": true, "goal_met": true}), nil
}

type requestReviewTool struct{ ctx *toolContext }

func (t *requestReviewTool) Name() string { return "request_review" }
func (t *requestReviewTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Ask the runner to open the review beat. prove_end is refused until then.",
		Parameters: tools.ObjectSchema([]string{"reason"}, map[string]tools.Schema{
			"reason": tools.StringSchema("Why the goal appears met"),
		}),
	}
}

type requestReviewArgs struct {
	Reason string `json:"reason"`
}

func (t *requestReviewTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in requestReviewArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(in.Reason) == "" {
		return "", fmt.Errorf("reason is required")
	}
	t.ctx.noteReview(in.Reason)
	return jsonResult(map[string]any{"ok": true, "review_requested": true}), nil
}

type resumeIntentTool struct{ ctx *toolContext }

func (t *resumeIntentTool) Name() string { return "resume_intent" }
func (t *resumeIntentTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Return a paused intent to the pending queue. Decide only. reason must name the new evidence.",
		Parameters: tools.ObjectSchema([]string{"intent_id", "reason"}, map[string]tools.Schema{
			"intent_id": tools.StringSchema("Paused intent id"),
			"reason":    tools.StringSchema("New evidence that makes the intent worth running"),
		}),
	}
}

type resumeIntentArgs struct {
	IntentID string `json:"intent_id"`
	Reason   string `json:"reason"`
}

func (t *resumeIntentTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in resumeIntentArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	id, err := t.ctx.resolveNodeID(in.IntentID, "intent_id")
	if err != nil {
		return "", err
	}
	if err := t.ctx.store.ResumeIntent(id, in.Reason); err != nil {
		return "", err
	}
	return jsonResult(map[string]any{"ok": true, "intent_id": id}), nil
}

type mergeFactsTool struct{ ctx *toolContext }

func (t *mergeFactsTool) Name() string { return "merge_facts" }
func (t *mergeFactsTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Merge two or more valid facts into one. Decide, or Bootstrap and Execute while concluding. The source facts are invalidated.",
		Parameters: tools.ObjectSchema([]string{"ids", "detail"}, map[string]tools.Schema{
			"ids":    tools.Schema{Type: "array", Description: "Fact ids", Items: &tools.Schema{Type: "string", Description: "Fact id"}},
			"detail": tools.StringSchema("Merged fact"),
		}),
	}
}

type mergeFactsArgs struct {
	IDs    []string `json:"ids"`
	Detail string   `json:"detail"`
}

func (t *mergeFactsTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in mergeFactsArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	role, _, _ := t.ctx.session()
	parentID := ""
	if role != RoleDecide {
		id, err := t.ctx.boundParent("")
		if err != nil {
			return "", err
		}
		parentID = id
	}
	n, err := t.ctx.store.MergeFacts(in.IDs, in.Detail, role, parentID)
	if err != nil {
		return "", err
	}
	return jsonResult(map[string]any{"ok": true, "id": n.LocalID}), nil
}

type listOpenIntentsTool struct{ ctx *toolContext }

func (t *listOpenIntentsTool) Name() string { return "list_open_intents" }
func (t *listOpenIntentsTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "List semantically open intents with exec_state and priority.",
		Parameters:  tools.ObjectSchema(nil, nil),
	}
}

func (t *listOpenIntentsTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	open := t.ctx.store.ListOpenIntents()
	items := make([]map[string]any, 0, len(open))
	for _, n := range open {
		items = append(items, map[string]any{
			"id": n.LocalID, "summary": n.Summary, "priority": n.Priority,
			"exec_state": n.ExecState, "depth": n.Depth,
		})
	}
	return jsonResult(map[string]any{"ok": true, "intents": items}), nil
}

type setPriorityTool struct{ ctx *toolContext }

func (t *setPriorityTool) Name() string { return "set_priority" }
func (t *setPriorityTool) Definition() tools.Tool {
	return tools.Tool{
		Name:        t.Name(),
		Description: "Change the priority of an open intent. Decide only.",
		Parameters: tools.ObjectSchema([]string{"intent_id", "priority"}, map[string]tools.Schema{
			"intent_id": tools.StringSchema("Intent id"),
			"priority":  tools.IntegerSchema("Priority 0-10"),
		}),
	}
}

type setPriorityArgs struct {
	IntentID string `json:"intent_id"`
	Priority int    `json:"priority"`
}

func (t *setPriorityTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in setPriorityArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	id, err := t.ctx.resolveNodeID(in.IntentID, "intent_id")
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
		Description: "Mark an open intent failed. Decide only.",
		Parameters: tools.ObjectSchema([]string{"intent_id", "reason"}, map[string]tools.Schema{
			"intent_id": tools.StringSchema("Intent id"),
			"reason":    tools.StringSchema("Why it is abandoned"),
		}),
	}
}

type abandonIntentArgs struct {
	IntentID string `json:"intent_id"`
	Reason   string `json:"reason"`
}

func (t *abandonIntentTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	if err := t.ctx.allow(t.Name()); err != nil {
		return "", err
	}
	var in abandonIntentArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	id, err := t.ctx.resolveNodeID(in.IntentID, "intent_id")
	if err != nil {
		return "", err
	}
	if err := t.ctx.store.AbandonIntent(id, in.Reason); err != nil {
		return "", err
	}
	return jsonResult(map[string]any{"ok": true, "intent_id": id}), nil
}
