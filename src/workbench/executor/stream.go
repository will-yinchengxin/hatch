package executor

const (
	EventLog    = "executor:log"    // {id, line, stream}  stream: stdout|stderr
	EventDone   = "executor:done"   // {id, exitCode}
	EventStatus = "executor:status" // {id, status}  status: running|stopped|error
)

type LogEvent struct {
	ID     string `json:"id"`
	Line   string `json:"line"`
	Stream string `json:"stream"` // "stdout" | "stderr"
}

type DoneEvent struct {
	ID       string `json:"id"`
	ExitCode int    `json:"exitCode"`
}

type StatusEvent struct {
	ID     string `json:"id"`
	Status string `json:"status"` // "running" | "stopped" | "error"
}

// Emitter wraps an event callback and provides typed event helpers.
type Emitter struct {
	emit func(event string, payload any)
}

func NewEmitter(emit func(event string, payload any)) *Emitter {
	return &Emitter{emit: emit}
}

func (e *Emitter) Log(id, line, stream string) {
	e.send(EventLog, LogEvent{ID: id, Line: line, Stream: stream})
}

func (e *Emitter) Done(id string, exitCode int) {
	e.send(EventDone, DoneEvent{ID: id, ExitCode: exitCode})
}

func (e *Emitter) Status(id, status string) {
	e.send(EventStatus, StatusEvent{ID: id, Status: status})
}

// An absent emitter or callback discards events.
func (e *Emitter) send(event string, payload any) {
	if e != nil && e.emit != nil {
		e.emit(event, payload)
	}
}
