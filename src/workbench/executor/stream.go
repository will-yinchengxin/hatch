package executor

import (
	"sync"
	"time"
	"unicode/utf8"
)

const (
	EventLogs   = "executor:logs"
	EventLog    = "executor:log"    // {id, line, stream}  stream: stdout|stderr
	EventDone   = "executor:done"   // {id, exitCode}
	EventStatus = "executor:status" // {id, status}  status: running|stopped|error
)

type LogEvent struct {
	ScriptPath string `json:"scriptPath,omitempty"`
	ID         string `json:"id"`
	Line       string `json:"line"`
	Stream     string `json:"stream"` // "stdout" | "stderr"
}

type DoneEvent struct {
	ScriptPath string `json:"scriptPath,omitempty"`
	ID         string `json:"id"`
	ExitCode   int    `json:"exitCode"`
}

type StatusEvent struct {
	ScriptPath string `json:"scriptPath,omitempty"`
	ID         string `json:"id"`
	Status     string `json:"status"` // "running" | "stopped" | "error"
}

// Emitter wraps an event callback and provides typed event helpers.
type Emitter struct {
	emit  func(event string, payload any)
	flush func()
}

func NewEmitter(emit func(event string, payload any)) *Emitter {
	return &Emitter{emit: emit}
}

// Flush delivers any queued logs synchronously. Unbatched emitters have no queue.
func (e *Emitter) Flush() {
	if e != nil && e.flush != nil {
		e.flush()
	}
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

const (
	batchBytes = 64 << 10
	batchLines = 128
	batchDelay = 40 * time.Millisecond
)

// One emitter per run (or long-lived service). The timer and both stream
// writers share the same lock through delivery, including terminal events.
func NewBatchedEmitter(path string, emit func(string, any)) *Emitter {
	if emit == nil {
		return NewEmitter(nil)
	}
	var mu sync.Mutex
	var timer *time.Timer
	var rows []LogEvent
	var size int
	flush := func() {
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		if len(rows) > 0 {
			emit(EventLogs, rows)
			rows, size = nil, 0
		}
	}
	appendRow := func(v LogEvent) {
		if len(rows) > 0 && (rows[0].ID != v.ID || size+len(v.Line) > batchBytes) {
			flush()
		}
		if timer == nil {
			var current *time.Timer
			current = time.AfterFunc(batchDelay, func() {
				mu.Lock()
				defer mu.Unlock()
				if timer == current {
					flush()
				}
			})
			timer = current
		}
		rows = append(rows, v)
		size += len(v.Line)
		if size >= batchBytes || len(rows) >= batchLines {
			flush()
		}
	}
	em := NewEmitter(func(event string, payload any) {
		mu.Lock()
		defer mu.Unlock()
		switch v := payload.(type) {
		case LogEvent:
			v.ScriptPath = path
			// Command headers can exceed the ordinary stream fragment size.
			for len(v.Line) > batchBytes {
				split := batchBytes
				for split > 0 && !utf8.RuneStart(v.Line[split]) {
					split--
				}
				if split == 0 {
					split = batchBytes
				}
				part := v
				part.Line = v.Line[:split]
				appendRow(part)
				v.Line = v.Line[split:]
			}
			appendRow(v)
			return
		case DoneEvent:
			v.ScriptPath = path
			payload = v
		case StatusEvent:
			v.ScriptPath = path
			payload = v
		}
		flush()
		emit(event, payload)
	})
	em.flush = func() {
		mu.Lock()
		defer mu.Unlock()
		flush()
	}
	return em
}
