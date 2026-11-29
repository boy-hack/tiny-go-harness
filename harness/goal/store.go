package goal

import (
	"context"
	"sync"
	"time"
)

// Event is an append-only audit record for one objective transition.
type Event struct {
	ObjectiveID string
	Kind        string
	Message     string
	At          time.Time
}

// Store persists the objective and its audit trail. Implementations must be
// safe for concurrent use by the controller and any observers.
type Store interface {
	Load(ctx context.Context) (*Objective, error)
	Save(ctx context.Context, objective *Objective) error
	AppendEvent(ctx context.Context, event Event) error
}

// MemoryStore keeps the objective in memory. It is the default when no store
// is supplied and is primarily useful for tests and single-process runs.
type MemoryStore struct {
	mu     sync.Mutex
	obj    *Objective
	events []Event
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{}
}

func (s *MemoryStore) Load(context.Context) (*Objective, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneObjective(s.obj), nil
}

func (s *MemoryStore) Save(_ context.Context, objective *Objective) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.obj = cloneObjective(objective)
	return nil
}

func (s *MemoryStore) AppendEvent(_ context.Context, event Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if event.At.IsZero() {
		event.At = time.Now()
	}
	s.events = append(s.events, event)
	return nil
}

// Events returns a copy of the audit trail.
func (s *MemoryStore) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Event, len(s.events))
	copy(out, s.events)
	return out
}

func cloneObjective(objective *Objective) *Objective {
	if objective == nil {
		return nil
	}
	clone := *objective
	if objective.PausedAt != nil {
		pausedAt := *objective.PausedAt
		clone.PausedAt = &pausedAt
	}
	return &clone
}
