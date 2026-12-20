package rsi

// Node is one activation from a forward run.
type Node struct {
	ID           string
	Kind         string
	State        string
	Exec         string
	Origin       string
	Falsifier    bool
	Outside      bool
	Contradicted bool
}

// Edge is a dependency recorded during the forward run.
type Edge struct {
	From string
	To   string
	Rel  string
}

// Tape is the scored record of one task. It is the forward activation, not a parameter.
type Tape struct {
	Task               string
	Status             string
	Success            bool
	Judge              string
	Turns              int
	TurnBudget         int
	ToolCalls          int
	ToolFailed         int
	EmptyDecide        int
	MaxEmpty           int
	ProveOutsideReview bool
	Nodes              []Node
	Edges              []Edge
}

// Task identifies one development or protected example.
type Task struct {
	ID string
}
