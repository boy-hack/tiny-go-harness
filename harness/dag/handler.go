package dag

// Handler observes DAG events. Handlers are invoked synchronously for every
// emitted event, in registration order, so they can drive side effects such as
// live snapshots without consuming the main output channel.
type Handler interface {
	HandleEvent(Event)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(Event)

// HandleEvent implements Handler.
func (f HandlerFunc) HandleEvent(ev Event) { f(ev) }
