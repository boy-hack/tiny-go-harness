package dag

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Store is an in-memory directed exploration graph. It is safe for concurrent
// use: graph tools from one phase may run in parallel.
type Store struct {
	mu    sync.RWMutex
	nodes map[string]*Node
	edges []Edge
	seq   int

	changeMu sync.Mutex
	onChange func()
	workDir  string
}

// NewStore returns an empty graph store.
func NewStore() *Store {
	return &Store{nodes: make(map[string]*Node)}
}

// SetWorkDir makes every mutation rewrite graph.yaml and graph.md in dir.
// An empty dir disables disk snapshots.
func (s *Store) SetWorkDir(dir string) {
	s.changeMu.Lock()
	s.workDir = strings.TrimSpace(dir)
	s.changeMu.Unlock()
}

// SetOnChange registers a callback invoked after every mutation. The callback
// runs outside the store lock. Passing nil disables notifications.
func (s *Store) SetOnChange(fn func()) {
	s.changeMu.Lock()
	s.onChange = fn
	s.changeMu.Unlock()
}

func (s *Store) notify() {
	s.changeMu.Lock()
	fn := s.onChange
	dir := s.workDir
	s.changeMu.Unlock()
	if dir != "" {
		_ = s.WriteYAML(dir)
		_ = s.WriteMarkdown(dir)
	}
	if fn != nil {
		fn()
	}
}

func (s *Store) nextIDLocked() string {
	s.seq++
	return fmt.Sprintf("n%d", s.seq)
}

// AddNode adds a node with the given fields.
func (s *Store) AddNode(kind NodeKind, state, origin, summary, detail string, priority int) *Node {
	return s.AddNodeExtra(kind, state, origin, summary, detail, priority, nil)
}

// AddNodeExtra adds a node with extra fields.
func (s *Store) AddNodeExtra(kind NodeKind, state, origin, summary, detail string, priority int, extra map[string]interface{}) *Node {
	s.mu.Lock()
	node := s.addNodeLocked(kind, state, origin, summary, detail, priority, extra)
	s.mu.Unlock()
	s.notify()
	return node
}

func (s *Store) addNodeLocked(kind NodeKind, state, origin, summary, detail string, priority int, extra map[string]interface{}) *Node {
	if kind == KindSubGoal {
		kind = KindIntent
	}
	exec := ExecDone
	if IsExecutableKind(kind) {
		exec = ExecPending
		if state == "" {
			state = StateOpen
		}
	}
	node := &Node{
		LocalID:   s.nextIDLocked(),
		Kind:      kind,
		State:     state,
		ExecState: exec,
		Origin:    origin,
		Summary:   summary,
		Detail:    detail,
		Extra:     cloneMap(extra),
		Priority:  priority,
		CreatedAt: time.Now(),
	}
	s.nodes[node.LocalID] = node
	return node
}

// UpdateNode updates state and text of a node. Empty state/summary/detail are
// left unchanged.
func (s *Store) UpdateNode(localID, state, summary, detail string) {
	s.mu.Lock()
	n, ok := s.nodes[localID]
	if !ok {
		s.mu.Unlock()
		return
	}
	if state != "" {
		n.State = state
		if state == StateDone || state == StateFailed {
			now := time.Now()
			n.CompletedAt = &now
		}
	}
	if summary != "" {
		n.Summary = summary
	}
	if detail != "" {
		n.Detail = detail
	}
	s.mu.Unlock()
	s.notify()
}

// SetState updates only the semantic state of a node.
func (s *Store) SetState(localID, state string) {
	s.UpdateNode(localID, state, "", "")
}

// AddEdge appends a directed edge.
func (s *Store) AddEdge(src, dst string, rel EdgeRel) {
	s.mu.Lock()
	s.edges = append(s.edges, Edge{Src: src, Dst: dst, Rel: rel})
	s.mu.Unlock()
	s.notify()
}

func (s *Store) addEdgeLocked(src, dst string, rel EdgeRel) {
	s.edges = append(s.edges, Edge{Src: src, Dst: dst, Rel: rel})
}

// Edges returns a copy of all edges.
func (s *Store) Edges() []Edge {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Edge, len(s.edges))
	copy(out, s.edges)
	return out
}

// GetNode returns the node with the given ID, or nil.
func (s *Store) GetNode(id string) *Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nodes[id]
}

// GetByKind returns every node of one kind.
func (s *Store) GetByKind(kind NodeKind) []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getByKindLocked(kind)
}

func (s *Store) getByKindLocked(kind NodeKind) []*Node {
	var result []*Node
	for _, n := range s.nodes {
		if n.Kind == kind {
			result = append(result, n)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		return result[i].LocalID < result[j].LocalID
	})
	return result
}

// ListOpenIntents returns semantically open executable nodes. Paused and
// running nodes are included; callers that dispatch work use ListReadyIntents.
func (s *Store) ListOpenIntents() []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*Node
	for _, n := range s.nodes {
		if IsExecutableKind(n.Kind) && n.State == StateOpen {
			result = append(result, n)
		}
	}
	sortReady(result)
	return result
}

// ListReadyIntents returns pending intents. Bootstrap is started by the runner,
// and paused intents stay out until resume_intent.
func (s *Store) ListReadyIntents() []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*Node
	for _, n := range s.nodes {
		if n.Kind == KindIntent && n.State == StateOpen && n.ExecState == ExecPending {
			result = append(result, n)
		}
	}
	sortReady(result)
	return result
}

func sortReady(nodes []*Node) {
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].Priority != nodes[j].Priority {
			return nodes[i].Priority > nodes[j].Priority
		}
		if nodes[i].Depth != nodes[j].Depth {
			return nodes[i].Depth < nodes[j].Depth
		}
		if nodes[i].CreatedAt.Equal(nodes[j].CreatedAt) {
			return nodes[i].LocalID < nodes[j].LocalID
		}
		return nodes[i].CreatedAt.Before(nodes[j].CreatedAt)
	})
}

// MarkRunning moves a pending executable node to exec_state=running.
func (s *Store) MarkRunning(id string) error {
	s.mu.Lock()
	n := s.nodes[id]
	if n == nil || !IsExecutableKind(n.Kind) {
		s.mu.Unlock()
		return fmt.Errorf("node %s is not executable", id)
	}
	if n.State != StateOpen || (n.ExecState != ExecPending && n.ExecState != ExecRunning) {
		s.mu.Unlock()
		return fmt.Errorf("node %s is %s/%s and cannot be started", id, n.State, n.ExecState)
	}
	n.ExecState = ExecRunning
	s.mu.Unlock()
	s.notify()
	return nil
}

// ConcludeIntentChecked closes the bound intent. paused keeps state=open.
// detail is required. Bootstrap is closed by CompleteBootstrap, not this method.
func (s *Store) ConcludeIntentChecked(id, state, detail string) error {
	if !IsValidConcludeState(state) {
		return fmt.Errorf("state must be done, failed, or paused")
	}
	detail = strings.TrimSpace(detail)
	s.mu.Lock()
	n := s.nodes[id]
	if n == nil || n.Kind != KindIntent {
		s.mu.Unlock()
		return fmt.Errorf("node %s is not an intent", id)
	}
	if detail == "" {
		s.mu.Unlock()
		return fmt.Errorf("detail is required")
	}
	if n.ExecState != ExecRunning {
		s.mu.Unlock()
		return fmt.Errorf("intent %s is %s and cannot be concluded", id, n.ExecState)
	}
	if state == ExecPaused {
		n.State = StateOpen
		n.ExecState = ExecPaused
		n.Detail = appendLine(n.Detail, "Paused: "+detail)
	} else {
		n.State = state
		n.ExecState = ExecDone
		now := time.Now()
		n.CompletedAt = &now
		n.Detail = appendLine(n.Detail, "Result: "+detail)
	}
	s.mu.Unlock()
	s.notify()
	return nil
}

// CompleteBootstrap marks a finished bootstrap node done. The runner calls this
// after the worker returns. An empty detail is allowed. Repeat calls are a no-op.
func (s *Store) CompleteBootstrap(id string) error {
	s.mu.Lock()
	n := s.nodes[id]
	if n == nil || n.Kind != KindBootstrap {
		s.mu.Unlock()
		return fmt.Errorf("node %s is not bootstrap", id)
	}
	if n.State == StateDone && n.ExecState == ExecDone {
		s.mu.Unlock()
		return nil
	}
	if n.State != StateOpen || (n.ExecState != ExecRunning && n.ExecState != ExecDone && n.ExecState != ExecPending) {
		s.mu.Unlock()
		return fmt.Errorf("bootstrap %s is %s/%s and cannot be completed", id, n.State, n.ExecState)
	}
	n.State = StateDone
	n.ExecState = ExecDone
	now := time.Now()
	n.CompletedAt = &now
	s.mu.Unlock()
	s.notify()
	return nil
}

// ResumeIntent returns a paused intent to the pending queue. Priority and depth
// stay as they were.
func (s *Store) ResumeIntent(id, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fmt.Errorf("reason is required")
	}
	s.mu.Lock()
	n := s.nodes[id]
	if n == nil || n.Kind != KindIntent || n.State != StateOpen || n.ExecState != ExecPaused {
		s.mu.Unlock()
		return fmt.Errorf("intent %s is not a paused intent", id)
	}
	n.ExecState = ExecPending
	n.Detail = appendLine(n.Detail, "Resumed: "+reason)
	s.mu.Unlock()
	s.notify()
	return nil
}

// FinishExecution records the worker result without changing a semantic
// conclusion the model already wrote. An error sets exec_state=failed and
// leaves state=open. A clean exit sets exec_state=done.
func (s *Store) FinishExecution(id string, err error) {
	s.mu.Lock()
	n := s.nodes[id]
	if n == nil || !IsExecutableKind(n.Kind) || n.ExecState != ExecRunning {
		s.mu.Unlock()
		return
	}
	if err != nil {
		n.ExecState = ExecFailed
	} else {
		n.ExecState = ExecDone
	}
	s.mu.Unlock()
	s.notify()
}

// SetNodeExtra sets one extra field on a node.
func (s *Store) SetNodeExtra(localID, key string, value any) {
	s.mu.Lock()
	n, ok := s.nodes[localID]
	if !ok || strings.TrimSpace(key) == "" {
		s.mu.Unlock()
		return
	}
	if n.Extra == nil {
		n.Extra = map[string]interface{}{}
	}
	n.Extra[key] = value
	s.mu.Unlock()
	s.notify()
}

// SkipOpenIntents marks every semantically open executable node failed so a
// proved goal does not keep scheduling them.
func (s *Store) SkipOpenIntents(reason string) int {
	s.mu.Lock()
	n := 0
	now := time.Now()
	for _, node := range s.nodes {
		if !IsExecutableKind(node.Kind) || node.State != StateOpen {
			continue
		}
		node.State = StateFailed
		node.ExecState = ExecDone
		node.CompletedAt = &now
		if reason != "" {
			node.Detail = appendLine(node.Detail, reason)
		}
		n++
	}
	s.mu.Unlock()
	if n > 0 {
		s.notify()
	}
	return n
}

// HasSimilarIntent reports whether an intent with a similar summary is already
// open or done.
func (s *Store) HasSimilarIntent(summary string) bool {
	summary = strings.TrimSpace(strings.ToLower(summary))
	if summary == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, node := range s.nodes {
		if node.Kind != KindIntent && node.Kind != KindSubGoal {
			continue
		}
		if node.State != StateOpen && node.State != StateDone {
			continue
		}
		if similarText(strings.TrimSpace(strings.ToLower(node.Summary)), summary) {
			return true
		}
	}
	return false
}

// HasDuplicateFact reports whether a fact with the same key or similar summary
// already exists and is still valid.
func (s *Store) HasDuplicateFact(data FactData) bool {
	key := FactKey(data)
	summary := strings.TrimSpace(strings.ToLower(data.Summary))
	if key == "" && summary == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, node := range s.nodes {
		if node.Kind != KindFact || node.State == StateFailed {
			continue
		}
		if key != "" {
			if extraStr(node.Extra, "key") == key {
				return true
			}
			continue
		}
		if similarText(strings.TrimSpace(strings.ToLower(node.Summary)), summary) {
			return true
		}
	}
	return false
}

func similarText(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	const minContainLen = 16
	if len(a) >= minContainLen && strings.Contains(b, a) {
		return true
	}
	if len(b) >= minContainLen && strings.Contains(a, b) {
		return true
	}
	return false
}

// AddFact writes a plain fact sourced from an intent.
func (s *Store) AddFact(summary, detail, sourceIntentID string) *Node {
	return s.AddFactData(FactData{Summary: summary, Detail: detail}, sourceIntentID)
}

// AddFactData writes a structured fact sourced from a worker node.
func (s *Store) AddFactData(data FactData, sourceIntentID string) *Node {
	node := s.AddNodeExtra(KindFact, StateDone, writeOriginFrom(s, sourceIntentID),
		data.Summary, data.Detail, 0, factExtra(data))
	if src := s.GetNode(sourceIntentID); src != nil {
		s.mu.Lock()
		if n := s.nodes[node.LocalID]; n != nil {
			n.Depth = src.Depth
		}
		s.mu.Unlock()
	}
	if sourceIntentID != "" {
		s.AddEdge(sourceIntentID, node.LocalID, RelYields)
	}
	return node
}

// UpdateFact corrects or invalidates an existing fact. Invalidated facts use
// state=failed and stay in the graph for review.
func (s *Store) UpdateFact(localID, summary, detail, reason, byIntentID string, invalidate bool) (*Node, error) {
	s.mu.Lock()
	n, ok := s.nodes[localID]
	if !ok {
		s.mu.Unlock()
		return nil, fmt.Errorf("node %s does not exist", localID)
	}
	if n.Kind != KindFact {
		s.mu.Unlock()
		return nil, fmt.Errorf("node %s is not a fact (kind=%s)", localID, n.Kind)
	}
	if strings.TrimSpace(reason) == "" {
		s.mu.Unlock()
		return nil, fmt.Errorf("reason is required")
	}
	if n.Extra == nil {
		n.Extra = map[string]interface{}{}
	}
	if invalidate {
		n.State = StateFailed
		n.Extra["invalidated_reason"] = reason
		n.Extra["invalidated_by"] = byIntentID
		n.Detail = "[invalidated] " + reason + "\n" + n.Detail
		now := time.Now()
		n.CompletedAt = &now
	} else {
		if strings.TrimSpace(summary) != "" {
			n.Summary = strings.TrimSpace(summary)
		}
		if strings.TrimSpace(detail) != "" {
			n.Detail = strings.TrimSpace(detail)
		}
		n.Extra["corrected_reason"] = reason
		n.Extra["corrected_by"] = byIntentID
	}
	s.mu.Unlock()
	s.notify()
	return n, nil
}

// AddFinding writes a reproducible finding sourced from a worker node.
func (s *Store) AddFinding(data FindingData, sourceIntentID string) *Node {
	extra := map[string]interface{}{}
	if data.Category != "" {
		extra["category"] = data.Category
	}
	if data.Kind != "" {
		extra["kind"] = data.Kind
	}
	node := s.AddNodeExtra(KindFinding, StateDone, writeOriginFrom(s, sourceIntentID),
		data.Summary, data.Evidence, 0, extra)
	if src := s.GetNode(sourceIntentID); src != nil {
		s.mu.Lock()
		if n := s.nodes[node.LocalID]; n != nil {
			n.Depth = src.Depth
		}
		s.mu.Unlock()
	}
	if sourceIntentID != "" {
		s.AddEdge(sourceIntentID, node.LocalID, RelYields)
	}
	return node
}

// AddIntentWithOpts adds a claimable intent. depth is parent depth + 1.
// based_on entries must be facts in state=done.
func (s *Store) AddIntentWithOpts(detail, parentID, origin string, opts IntentOpts) (*Node, error) {
	detail = strings.TrimSpace(detail)
	opts.Acceptance = strings.TrimSpace(opts.Acceptance)
	opts.Falsifier = strings.TrimSpace(opts.Falsifier)
	if detail == "" || opts.Acceptance == "" || opts.Falsifier == "" {
		return nil, fmt.Errorf("detail, acceptance, and falsifier are required")
	}
	if opts.Priority < 0 || opts.Priority > 10 {
		return nil, fmt.Errorf("priority must be an integer from 0 to 10")
	}
	s.mu.Lock()
	parent := s.nodes[parentID]
	if parent == nil || (parent.Kind != KindBegin && parent.Kind != KindBootstrap && parent.Kind != KindIntent) {
		s.mu.Unlock()
		return nil, fmt.Errorf("parent_id must be begin, bootstrap, or intent")
	}
	for _, id := range opts.BasedOn {
		n := s.nodes[id]
		if n == nil || n.Kind != KindFact || n.State != StateDone {
			s.mu.Unlock()
			return nil, fmt.Errorf("based_on %s must be a valid fact", id)
		}
	}
	full := detail + "\nAcceptance: " + opts.Acceptance + "\nFalsifier: " + opts.Falsifier
	n := s.addNodeLocked(KindIntent, StateOpen, origin, firstLine(detail), full, opts.Priority, nil)
	n.ExecState = ExecPending
	n.Depth = parent.Depth + 1
	if note := strings.TrimSpace(opts.Note); note != "" {
		n.Note = note
	}
	s.addEdgeLocked(parentID, n.LocalID, RelSpawns)
	for _, id := range opts.BasedOn {
		s.addEdgeLocked(id, n.LocalID, RelDerivedFrom)
	}
	s.mu.Unlock()
	s.notify()
	return n, nil
}

// AddBootstrap adds the first worker node under begin.
func (s *Store) AddBootstrap(summary, rationale, sourceID string, priority int) *Node {
	node := s.AddNode(KindBootstrap, StateOpen, "system", summary, rationale, priority)
	if sourceID != "" {
		s.AddEdge(sourceID, node.LocalID, RelSpawns)
	}
	return node
}

// MergeFacts collapses two or more valid facts into one and marks the sources failed.
func (s *Store) MergeFacts(ids []string, detail, origin, parentID string) (*Node, error) {
	detail = strings.TrimSpace(detail)
	if len(ids) < 2 || detail == "" {
		return nil, fmt.Errorf("merge_facts requires at least two facts and detail")
	}
	s.mu.Lock()
	for _, id := range ids {
		old := s.nodes[id]
		if old == nil || old.Kind != KindFact || old.State != StateDone {
			s.mu.Unlock()
			return nil, fmt.Errorf("%s is not a valid fact", id)
		}
	}
	n := s.addNodeLocked(KindFact, StateDone, origin, firstLine(detail), detail, 0, nil)
	if parent := s.nodes[strings.TrimSpace(parentID)]; parent != nil && IsExecutableKind(parent.Kind) {
		n.Depth = parent.Depth
		s.addEdgeLocked(parent.LocalID, n.LocalID, RelYields)
	}
	for _, id := range ids {
		old := s.nodes[id]
		if n.Depth < old.Depth {
			n.Depth = old.Depth
		}
		old.State = StateFailed
		s.addEdgeLocked(id, n.LocalID, RelDerivedFrom)
	}
	s.mu.Unlock()
	s.notify()
	return n, nil
}

// SetPriority adjusts the priority of an open intent. The value must be 0–10.
func (s *Store) SetPriority(localID string, priority int) error {
	if priority < 0 || priority > 10 {
		return fmt.Errorf("priority must be an integer from 0 to 10")
	}
	s.mu.Lock()
	n, ok := s.nodes[localID]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("node %s does not exist", localID)
	}
	if n.Kind != KindIntent {
		s.mu.Unlock()
		return fmt.Errorf("node %s is not an intent", localID)
	}
	if n.State != StateOpen {
		s.mu.Unlock()
		return fmt.Errorf("node %s has state=%s; cannot change priority", localID, n.State)
	}
	n.Priority = priority
	s.mu.Unlock()
	s.notify()
	return nil
}

// AbandonIntent marks an open intent failed.
func (s *Store) AbandonIntent(localID, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fmt.Errorf("reason is required")
	}
	s.mu.Lock()
	n, ok := s.nodes[localID]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("node %s does not exist", localID)
	}
	if n.Kind != KindIntent || n.State != StateOpen {
		s.mu.Unlock()
		return fmt.Errorf("intent %s cannot be abandoned", localID)
	}
	n.State = StateFailed
	n.ExecState = ExecDone
	now := time.Now()
	n.CompletedAt = &now
	n.Detail = appendLine(n.Detail, "Abandoned: "+reason)
	if n.Extra == nil {
		n.Extra = map[string]interface{}{}
	}
	n.Extra["abandon_reason"] = reason
	s.mu.Unlock()
	s.notify()
	return nil
}

// MarkGoalDone marks a legacy goal or begin node done.
func (s *Store) MarkGoalDone(goalLocalID string) {
	s.mu.Lock()
	if n, ok := s.nodes[goalLocalID]; ok && (n.Kind == KindGoal || n.Kind == KindBegin) {
		n.State = StateDone
		now := time.Now()
		n.CompletedAt = &now
	}
	s.mu.Unlock()
	s.notify()
}

// CheckAllGoalsDone reports whether legacy kind=goal nodes all exist and are done.
func (s *Store) CheckAllGoalsDone() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var goals int
	for _, n := range s.nodes {
		if n.Kind != KindGoal {
			continue
		}
		goals++
		if n.State != StateDone {
			return false
		}
	}
	return goals > 0
}

// MarkEndDone marks the end node done.
func (s *Store) MarkEndDone() {
	s.mu.Lock()
	for _, n := range s.nodes {
		if n.Kind == KindEnd {
			n.State = StateDone
			n.ExecState = ExecDone
			now := time.Now()
			n.CompletedAt = &now
		}
	}
	s.mu.Unlock()
	s.notify()
}

// EndDone reports whether the end node exists and is done.
func (s *Store) EndDone() bool {
	end := s.GetEndNode()
	return end != nil && end.State == StateDone
}

// GetEndNode returns the first end node, or nil.
func (s *Store) GetEndNode() *Node {
	nodes := s.GetByKind(KindEnd)
	if len(nodes) > 0 {
		return nodes[0]
	}
	return nil
}

// GetBeginNode returns the first begin node, or nil.
func (s *Store) GetBeginNode() *Node {
	nodes := s.GetByKind(KindBegin)
	if len(nodes) > 0 {
		return nodes[0]
	}
	return nil
}

// GetGoalNodes returns legacy goal nodes, or the begin node when there are none.
func (s *Store) GetGoalNodes() []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*Node
	for _, n := range s.nodes {
		if n.Kind == KindGoal {
			result = append(result, n)
		}
	}
	if len(result) > 0 {
		sort.SliceStable(result, func(i, j int) bool {
			return result[i].CreatedAt.Before(result[j].CreatedAt)
		})
		return result
	}
	for _, n := range s.nodes {
		if n.Kind == KindBegin {
			return []*Node{n}
		}
	}
	return nil
}

// LatestFinding returns the newest finding yielded by parentID.
func (s *Store) LatestFinding(parentID string) *Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var found *Node
	for _, e := range s.edges {
		if e.Src != parentID || e.Rel != RelYields {
			continue
		}
		n := s.nodes[e.Dst]
		if n == nil || n.Kind != KindFinding || n.State == StateFailed {
			continue
		}
		if found == nil || n.CreatedAt.After(found.CreatedAt) {
			found = n
		}
	}
	return found
}

// FactsRelatedToIntent returns facts yielded by an intent and its parent.
func (s *Store) FactsRelatedToIntent(intentID string, limit int) []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 {
		limit = 8
	}
	seen := map[string]bool{}
	var out []*Node
	add := func(id string) {
		if seen[id] || len(out) >= limit {
			return
		}
		n, ok := s.nodes[id]
		if !ok || n.Kind != KindFact || n.State == StateFailed {
			return
		}
		seen[id] = true
		out = append(out, n)
	}
	parent := parentIDLocked(s, intentID)
	collect := func(src string) {
		if src == "" {
			return
		}
		for _, e := range s.edges {
			if e.Src == src && e.Rel == RelYields {
				add(e.Dst)
			}
		}
	}
	collect(intentID)
	collect(parent)
	return out
}

// GetRecentFacts returns the most recent valid facts.
func (s *Store) GetRecentFacts(limit int) []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*Node
	for _, n := range s.nodes {
		if n.Kind == KindFact && n.State != StateFailed {
			result = append(result, n)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		return result[j].CreatedAt.Before(result[i].CreatedAt)
	})
	if limit > 0 && len(result) > limit {
		result = result[:limit]
	}
	return result
}

// GetFindings returns all finding nodes.
func (s *Store) GetFindings() []*Node {
	return s.GetByKind(KindFinding)
}

// CountIntents returns the number of intent nodes.
func (s *Store) CountIntents() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, node := range s.nodes {
		if node.Kind == KindIntent {
			n++
		}
	}
	return n
}

// CountOpenChildren returns semantically open intents spawned by a parent.
func (s *Store) CountOpenChildren(parentID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, e := range s.edges {
		if e.Src != parentID || e.Rel != RelSpawns {
			continue
		}
		child := s.nodes[e.Dst]
		if child != nil && child.Kind == KindIntent && child.State == StateOpen {
			n++
		}
	}
	return n
}

// GetAllNodes returns all nodes in arbitrary order.
func (s *Store) GetAllNodes() []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*Node
	for _, n := range s.nodes {
		result = append(result, n)
	}
	return result
}

// Snapshot returns an ordered, consistent copy of the graph.
func (s *Store) Snapshot() ([]Node, []Edge) {
	s.mu.RLock()
	defer s.mu.RUnlock()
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

// DumpSummary returns a compact single-line summary.
func (s *Store) DumpSummary() string {
	nodes, edges := s.Snapshot()
	counts := map[NodeKind]int{}
	for _, n := range nodes {
		counts[n.Kind]++
	}
	return fmt.Sprintf("counts{begin=%d bootstrap=%d intent=%d fact=%d finding=%d end=%d} edges=%d",
		counts[KindBegin], counts[KindBootstrap], counts[KindIntent],
		counts[KindFact], counts[KindFinding], counts[KindEnd], len(edges))
}

func parentIDLocked(s *Store, id string) string {
	for _, e := range s.edges {
		if e.Dst == id && e.Rel == RelSpawns {
			return e.Src
		}
	}
	return ""
}

func writeOriginFrom(s *Store, sourceIntentID string) string {
	n := s.GetNode(sourceIntentID)
	if n == nil {
		return "executor"
	}
	if n.Kind == KindBootstrap {
		return "bootstrap"
	}
	if n.Origin == "decide" {
		return "decide"
	}
	return "executor"
}

func cloneNode(n *Node) Node {
	if n == nil {
		return Node{}
	}
	c := *n
	c.Extra = cloneMap(n.Extra)
	if n.CompletedAt != nil {
		t := *n.CompletedAt
		c.CompletedAt = &t
	}
	return c
}

func cloneMap(in map[string]interface{}) map[string]interface{} {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func extraStr(extra map[string]interface{}, key string) string {
	if extra == nil {
		return ""
	}
	v, _ := extra[key].(string)
	return v
}

func appendLine(base, line string) string {
	base = strings.TrimRight(base, "\n")
	if base == "" {
		return line
	}
	return base + "\n" + line
}

func firstLine(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	const limit = 160
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit]) + "…"
}
