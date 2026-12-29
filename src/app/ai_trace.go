package app

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"time"

	"hatch/ai/llm"
	"hatch/core/fsutil"
)

// ─── AI · 调用日志 ───────────────────────────────────────────────────────────

// Serialize append/clear ordering without making shutdown acquire the gate.
func (a *App) enterTrace(ctx context.Context) error {
	a.tracesMu.Lock()
	if a.traceGate == nil {
		a.traceGate = make(chan struct{}, 1)
	}
	gate := a.traceGate
	a.tracesMu.Unlock()
	select {
	case gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *App) flushTraces() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return a.traceWriter.Flush(ctx)
}

// recordTrace keeps the trace in memory, appends it to today's JSONL file and
// emits "ai:trace" to the frontend.
func (a *App) recordTrace(t llm.Trace) {
	a.recordTraceWithEmitter(t, a.emit)
}

func (a *App) recordTraceWithEmitter(t llm.Trace, emit func(string, any)) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := a.enterTrace(ctx); err != nil {
		slog.Warn("trace admission", "error", err)
		return
	}
	defer func() { <-a.traceGate }()
	a.tracesMu.Lock()
	if a.tracesClosed {
		a.tracesMu.Unlock()
		return
	}
	if t.ID == 0 {
		// A live ID must remain unambiguous after eviction and app restart.
		a.traceSeq = max(a.traceSeq+1, time.Now().UnixMicro())
		t.ID = a.traceSeq
	}
	const budget = 4 << 20
	a.traces = append([]llm.Trace{t}, a.traces...)
	a.traceBytes += t.PayloadBytes()
	for len(a.traces) > maxTraces || a.traceBytes > budget {
		last := len(a.traces) - 1
		a.traceBytes -= a.traces[last].PayloadBytes()
		a.traces[last] = llm.Trace{}
		a.traces = a.traces[:last]
	}
	a.tracesMu.Unlock()
	if dir, err := a.traceDir(); err == nil {
		if err := a.traceWriter.Append(ctx, dir, t, a.traceRetainDays()); err != nil {
			slog.Warn("trace not queued", "error", err)
		}
	}
	emit("ai:trace", t.LiveSummary())
}

// traceDir returns (and creates) the configured or default trace directory.
func (a *App) traceDir() (string, error) {
	if err := a.waitReady(); err != nil {
		return "", err
	}
	a.mu.RLock()
	custom := a.cfg.TraceLogDir
	a.mu.RUnlock()
	if custom != "" {
		if err := fsutil.CheckDirPath(custom); err != nil {
			return "", err
		}
		return custom, os.MkdirAll(custom, 0o700)
	}
	if _, err := os.UserConfigDir(); err != nil {
		return "", err
	}
	dir := llm.DefaultTraceDir()
	if err := fsutil.CheckDirPath(dir); err != nil {
		return "", err
	}
	return dir, fsutil.PrivateDir(dir)
}

func (a *App) traceRetainDays() int {
	a.waitReady()
	a.mu.RLock()
	d := a.cfg.AI.TraceRetainDays
	a.mu.RUnlock()
	if d <= 0 {
		return llm.DefaultTraceRetainDays
	}
	return d
}

// GetAITraces returns all persisted traces within the retain window (newest first).
func (a *App) GetAITraces() []llm.Trace {
	dir, err := a.traceDir()
	if err != nil {
		a.tracesMu.Lock()
		out := make([]llm.Trace, len(a.traces))
		copy(out, a.traces)
		a.tracesMu.Unlock()
		return out
	}
	if a.flushTraces() != nil {
		return nil
	}
	return llm.ReadTraces(dir, a.traceRetainDays())
}

// ClearAITraces drops in-memory traces and deletes every trace file.
func (a *App) ClearAITraces() {
	if err := a.clearTraces(); err != nil {
		slog.Warn("trace cleanup", "error", err)
		a.emit("ai:trace-error", err.Error())
	}
}

func (a *App) clearTraces() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := a.enterTrace(ctx); err != nil {
		return err
	}
	defer func() { <-a.traceGate }()
	dir, err := a.traceDir()
	if err != nil {
		return err
	}
	if err := a.traceWriter.Clear(ctx, dir); err != nil {
		return err
	}
	a.tracesMu.Lock()
	a.traces = nil
	a.traceBytes = 0
	a.tracesMu.Unlock()
	return nil
}

// GetAITraceStorageInfo summarizes the trace directory.
func (a *App) GetAITraceStorageInfo() llm.TraceStorageInfo {
	retainDays := a.traceRetainDays()
	dir, err := a.traceDir()
	if err != nil {
		return llm.TraceStorageInfo{Dir: dir, RetainDays: retainDays}
	}
	if a.flushTraces() != nil {
		return llm.TraceStorageInfo{Dir: dir, RetainDays: retainDays}
	}
	return llm.TraceStorage(dir, retainDays)
}

func (a *App) GetAITraceSummaries(limit int, beforeID string) (llm.TracePage, error) {
	dir, err := a.traceDir()
	if err != nil {
		return llm.TracePage{}, err
	}
	if err = a.flushTraces(); err != nil {
		return llm.TracePage{}, err
	}
	return llm.ReadTraceSummaries(dir, a.traceRetainDays(), limit, beforeID)
}

func (a *App) GetAITraceDetail(id string) (*llm.TraceEntry, error) {
	if strings.HasPrefix(id, "live:") {
		a.tracesMu.Lock()
		for _, t := range a.traces {
			if t.LiveSummary().ID == id {
				a.tracesMu.Unlock()
				return &t, nil
			}
		}
		a.tracesMu.Unlock()
		// A single oversized trace may bypass the ring entirely.
		if err := a.flushTraces(); err != nil {
			return nil, err
		}
	}
	dir, err := a.traceDir()
	if err != nil {
		return nil, err
	}
	return llm.ReadTraceByID(dir, a.traceRetainDays(), id)
}
