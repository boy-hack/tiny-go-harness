package dag

import "time"

// RunState is a point-in-time snapshot of scheduler progress. It rides along
// with events that change what the live graph view should show.
type RunState struct {
	Goal      string    `json:"goal"`
	Expected  string    `json:"expected"`
	Phase     string    `json:"phase"`
	Beat      string    `json:"beat,omitempty"`
	Round     int       `json:"round"`
	CurrentID string    `json:"current_id,omitempty"`
	EndDone   bool      `json:"end_done"`
	Summary   string    `json:"summary"`
	StartedAt time.Time `json:"started_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
