package dag

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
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
}

// NewStore returns an empty graph store.
func NewStore() *Store {
	return &Store{nodes: make(map[string]*Node)}
}

// SetOnChange registers a callback invoked after every mutation. The callback
// runs outside the store lock, so it may safely read the store. Passing nil
// disables notifications. It is intended for live snapshots such as HTML.
func (s *Store) SetOnChange(fn func()) {
	s.changeMu.Lock()
	s.onChange = fn
	s.changeMu.Unlock()
}

func (s *Store) notify() {
	s.changeMu.Lock()
	fn := s.onChange
	s.changeMu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *Store) nextID() string {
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
	node := &Node{
		LocalID:   s.nextID(),
		Kind:      kind,
		State:     state,
		Origin:    origin,
		Summary:   summary,
		Detail:    detail,
		Extra:     cloneMap(extra),
		Priority:  priority,
		CreatedAt: time.Now(),
	}
	s.nodes[node.LocalID] = node
	s.mu.Unlock()
	s.notify()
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
		if isTerminal(state) {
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

// SetState updates only the state of a node.
func (s *Store) SetState(localID, state string) {
	s.UpdateNode(localID, state, "", "")
}

func isTerminal(state string) bool {
	switch state {
	case StateDone, StateError, StateBlocked, StateSkipped, StateAbandoned, StateInvalidated:
		return true
	}
	return false
}

// AddEdge appends a directed edge.
func (s *Store) AddEdge(src, dst string, rel EdgeRel) {
	s.mu.Lock()
	s.edges = append(s.edges, Edge{Src: src, Dst: dst, Rel: rel})
	s.mu.Unlock()
	s.notify()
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
	var result []*Node
	for _, n := range s.nodes {
		if n.Kind == kind {
			result = append(result, n)
		}
	}
	return result
}

// ListOpenIntents returns claimable open nodes ordered by priority then age.
func (s *Store) ListOpenIntents() []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*Node
	for _, n := range s.nodes {
		if IsExecutableKind(n.Kind) && n.State == StateOpen {
			result = append(result, n)
		}
	}
	sortByPriority(result)
	return result
}

func sortByPriority(nodes []*Node) {
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].Priority != nodes[j].Priority {
			return nodes[i].Priority > nodes[j].Priority
		}
		return nodes[i].CreatedAt.Before(nodes[j].CreatedAt)
	})
}

// MaxParallelIntents is the number of independent intents claimed at once.
// Execute is serial to avoid writers stepping on each other.
const MaxParallelIntents = 1

// ClaimIntent claims one executable node.
func (s *Store) ClaimIntent() *Node {
	claimed := s.ClaimIndependent(1)
	if len(claimed) == 0 {
		return nil
	}
	return claimed[0]
}

// ClaimIndependent claims up to maxN executable open nodes with no running
// ancestor. Bootstrap is exclusive: when one is open it is claimed alone.
func (s *Store) ClaimIndependent(maxN int) []*Node {
	if maxN <= 0 {
		maxN = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var open []*Node
	for _, n := range s.nodes {
		if IsExecutableKind(n.Kind) && n.State == StateOpen {
			open = append(open, n)
		}
	}
	sortByPriority(open)

	for _, n := range open {
		if n.Kind == KindBootstrap && !hasRunningAncestorLocked(s, n.LocalID) {
			n.State = StateRunning
			return []*Node{n}
		}
	}

	claimedIDs := map[string]bool{}
	var out []*Node
	for _, n := range open {
		if len(out) >= maxN {
			break
		}
		if n.Kind == KindBootstrap {
			continue
		}
		if hasRunningAncestorLocked(s, n.LocalID) {
			continue
		}
		if ancestorInSetLocked(s, n.LocalID, claimedIDs) {
			continue
		}
		n.State = StateRunning
		claimedIDs[n.LocalID] = true
		out = append(out, n)
	}
	return out
}

func hasRunningAncestorLocked(s *Store, id string) bool {
	seen := map[string]bool{}
	cur := parentIDLocked(s, id)
	for cur != "" && !seen[cur] {
		seen[cur] = true
		n := s.nodes[cur]
		if n != nil && IsExecutableKind(n.Kind) && n.State == StateRunning {
			return true
		}
		cur = parentIDLocked(s, cur)
	}
	return false
}

func ancestorInSetLocked(s *Store, id string, set map[string]bool) bool {
	seen := map[string]bool{}
	cur := parentIDLocked(s, id)
	for cur != "" && !seen[cur] {
		if set[cur] {
			return true
		}
		seen[cur] = true
		cur = parentIDLocked(s, cur)
	}
	return false
}

// ConcludeIntent ends an executable node with a terminal state and note.
func (s *Store) ConcludeIntent(localID, state, note string) {
	s.mu.Lock()
	n, ok := s.nodes[localID]
	if !ok {
		s.mu.Unlock()
		return
	}
	n.State = state
	now := time.Now()
	n.CompletedAt = &now
	if note != "" {
		n.Detail = note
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

// SkipOpenIntents marks every open executable node skipped and returns the
// count. It is used when the goal is proved to prune remaining work.
func (s *Store) SkipOpenIntents(reason string) int {
	s.mu.Lock()
	n := 0
	now := time.Now()
	for _, node := range s.nodes {
		if !IsExecutableKind(node.Kind) || node.State != StateOpen {
			continue
		}
		node.State = StateSkipped
		node.CompletedAt = &now
		if reason != "" {
			node.Detail = reason
		}
		n++
	}
	s.mu.Unlock()
	if n > 0 {
		s.notify()
	}
	return n
}

// HasSimilarIntent reports whether a subgoal/intent with a similar summary
// already exists in an open, running, or done state.
func (s *Store) HasSimilarIntent(summary string) bool {
	summary = strings.TrimSpace(strings.ToLower(summary))
	if summary == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, node := range s.nodes {
		if node.Kind != KindSubGoal && node.Kind != KindIntent {
			continue
		}
		switch node.State {
		case StateOpen, StateRunning, StateDone:
		default:
			continue
		}
		if similarText(strings.TrimSpace(strings.ToLower(node.Summary)), summary) {
			return true
		}
	}
	return false
}

// HasDuplicateFact reports whether a fact with the same key or similar summary
// already exists and is not invalidated.
func (s *Store) HasDuplicateFact(data FactData) bool {
	key := FactKey(data)
	summary := strings.TrimSpace(strings.ToLower(data.Summary))
	if key == "" && summary == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, node := range s.nodes {
		if node.Kind != KindFact || node.State == StateInvalidated {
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

// AddFactData writes a structured fact sourced from an intent.
func (s *Store) AddFactData(data FactData, sourceIntentID string) *Node {
	node := s.AddNodeExtra(KindFact, StateDone, writeOriginFrom(s, sourceIntentID),
		data.Summary, data.Detail, 5, factExtra(data))
	if sourceIntentID != "" {
		s.AddEdge(sourceIntentID, node.LocalID, RelYields)
	}
	return node
}

// UpdateFact corrects or invalidates an existing fact.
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
		n.State = StateInvalidated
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

// AddFinding writes a reproducible finding sourced from an intent.
func (s *Store) AddFinding(data FindingData, sourceIntentID string) *Node {
	extra := map[string]interface{}{}
	if data.Category != "" {
		extra["category"] = data.Category
	}
	if data.Kind != "" {
		extra["kind"] = data.Kind
	}
	node := s.AddNodeExtra(KindFinding, StateDone, writeOriginFrom(s, sourceIntentID),
		data.Summary, data.Evidence, 5, extra)
	if sourceIntentID != "" {
		s.AddEdge(sourceIntentID, node.LocalID, RelYields)
	}
	return node
}

// AddIntent adds a non-claimable means record under a source node.
func (s *Store) AddIntent(summary, rationale, sourceID, origin string, priority int) *Node {
	node := s.AddNode(KindIntent, StateOpen, origin, summary, rationale, priority)
	if sourceID != "" {
		s.AddEdge(sourceID, node.LocalID, RelSpawns)
	}
	return node
}

// AddSubGoal adds a claimable subgoal under a parent node.
func (s *Store) AddSubGoal(summary, detail, parentID, origin string, priority int) (*Node, error) {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return nil, fmt.Errorf("subgoal summary is required")
	}
	if origin == "" {
		origin = "decide"
	}
	if priority <= 0 {
		priority = 10
	}
	node := s.AddNode(KindSubGoal, StateOpen, origin, summary, detail, priority)
	if parentID != "" {
		s.AddEdge(parentID, node.LocalID, RelSpawns)
	}
	return node, nil
}

// AddBootstrap adds the first claimable node.
func (s *Store) AddBootstrap(summary, rationale, sourceID string, priority int) *Node {
	node := s.AddNode(KindBootstrap, StateOpen, "system", summary, rationale, priority)
	if sourceID != "" {
		s.AddEdge(sourceID, node.LocalID, RelSpawns)
	}
	return node
}

// SetPriority adjusts the priority of an open or running intent/subgoal.
func (s *Store) SetPriority(localID string, priority int) error {
	s.mu.Lock()
	n, ok := s.nodes[localID]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("node %s does not exist", localID)
	}
	if n.Kind != KindSubGoal && n.Kind != KindIntent {
		s.mu.Unlock()
		return fmt.Errorf("node %s is not a subgoal or intent", localID)
	}
	if n.State != StateOpen && n.State != StateRunning {
		s.mu.Unlock()
		return fmt.Errorf("node %s has state=%s; cannot change priority", localID, n.State)
	}
	if priority < 1 {
		priority = 1
	}
	if priority > 10 {
		priority = 10
	}
	n.Priority = priority
	s.mu.Unlock()
	s.notify()
	return nil
}

// AbandonIntent abandons an open or running intent/subgoal with a reason.
func (s *Store) AbandonIntent(localID, reason string) error {
	s.mu.Lock()
	n, ok := s.nodes[localID]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("node %s does not exist", localID)
	}
	if n.Kind != KindSubGoal && n.Kind != KindIntent {
		s.mu.Unlock()
		return fmt.Errorf("node %s is not a subgoal or intent", localID)
	}
	if n.State != StateOpen && n.State != StateRunning {
		s.mu.Unlock()
		return fmt.Errorf("node %s has state=%s; cannot abandon", localID, n.State)
	}
	n.State = StateAbandoned
	now := time.Now()
	n.CompletedAt = &now
	if strings.TrimSpace(reason) != "" {
		n.Detail = strings.TrimSpace(reason)
	} else if n.Detail == "" {
		n.Detail = "abandoned during planning (no reason provided)"
	}
	if n.Extra == nil {
		n.Extra = map[string]interface{}{}
	}
	n.Extra["abandon_reason"] = n.Detail
	s.mu.Unlock()
	s.notify()
	return nil
}

// MarkGoalDone marks a goal or begin node done.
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

// CheckAllGoalsDone reports whether legacy kind=goal nodes all exist and are
// done. New graphs complete via the end node instead.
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

// GetGoalNodes returns legacy goal nodes, or the begin node as the single goal
// in the new "begin is the goal" layout.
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
		if !ok || n.Kind != KindFact || n.State == StateInvalidated {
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

// GetRecentFacts returns the most recent non-invalidated facts.
func (s *Store) GetRecentFacts(limit int) []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*Node
	for _, n := range s.nodes {
		if n.Kind == KindFact && n.State != StateInvalidated {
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

// GetFindings returns all findings.
func (s *Store) GetFindings() []*Node {
	return s.GetByKind(KindFinding)
}

// GetOpenIntentsForPlanner returns open/running executable nodes, newest first.
func (s *Store) GetOpenIntentsForPlanner(limit int) []*Node {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*Node
	for _, n := range s.nodes {
		if IsExecutableKind(n.Kind) && (n.State == StateOpen || n.State == StateRunning) {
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

// HasLiveSubGoals reports whether any claimable node is open or running with no
// running ancestor (that is, whether the engine can still make progress).
func (s *Store) HasLiveSubGoals() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, n := range s.nodes {
		if !IsExecutableKind(n.Kind) || (n.State != StateOpen && n.State != StateRunning) {
			continue
		}
		if n.State == StateOpen && hasRunningAncestorLocked(s, n.LocalID) {
			continue
		}
		return true
	}
	return false
}

// CountIntents returns the number of executable nodes.
func (s *Store) CountIntents() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, node := range s.nodes {
		if IsExecutableKind(node.Kind) {
			n++
		}
	}
	return n
}

// CountOpenChildren returns open/running children spawned by a parent.
func (s *Store) CountOpenChildren(parentID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, e := range s.edges {
		if e.Src != parentID || e.Rel != RelSpawns {
			continue
		}
		if child, ok := s.nodes[e.Dst]; ok {
			switch child.Kind {
			case KindIntent, KindBootstrap, KindSubGoal:
				if child.State == StateOpen || child.State == StateRunning {
					n++
				}
			}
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

// DumpSummary returns a compact single-line human-readable summary.
func (s *Store) DumpSummary() string {
	nodes, edges := s.Snapshot()
	counts := map[NodeKind]int{}
	for _, n := range nodes {
		counts[n.Kind]++
	}
	return fmt.Sprintf("counts{begin=%d goal=%d intent=%d bootstrap=%d subgoal=%d fact=%d finding=%d end=%d hint=%d} edges=%d",
		counts[KindBegin], counts[KindGoal], counts[KindIntent], counts[KindBootstrap],
		counts[KindSubGoal], counts[KindFact], counts[KindFinding], counts[KindEnd],
		counts[KindHint], len(edges))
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
	if n.Origin == "reviewer" || n.Origin == "decide" {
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
