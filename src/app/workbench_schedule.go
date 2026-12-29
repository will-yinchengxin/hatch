package app

import (
	"os"
	"slices"
	"strings"
	"time"

	"hatch/core/config"
	"hatch/workbench/executor"
	"hatch/workbench/scanner"
	"hatch/workbench/scheduler"
)

// ─── 工作台 · 定时任务 ───────────────────────────────────────────────────────

type SchedulePreview struct {
	Valid   bool   `json:"valid"`
	NextRun int64  `json:"nextRun"`
	Error   string `json:"error,omitempty"`
}

func (a *App) PreviewSchedule(spec string) SchedulePreview {
	if strings.TrimSpace(spec) == "" {
		return SchedulePreview{Valid: true}
	}
	next, err := scheduler.ParseSchedule(spec)
	if err != nil {
		return SchedulePreview{Error: err.Error()}
	}
	return SchedulePreview{Valid: true, NextRun: next(time.Now()).Unix()}
}

// ScheduleInfo describes a registered schedule job and its next fire time.
type ScheduleInfo struct {
	Path     string `json:"path"`
	Schedule string `json:"schedule"`
	NextRun  int64  `json:"nextRun"` // unix seconds; 0 if unknown
}

// ensureScheduler lazily creates the scheduler.
func (a *App) ensureScheduler() *scheduler.Scheduler {
	if err := a.waitReady(); err != nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.shuttingDown || a.recoveryRequired {
		return nil
	}
	if a.sched == nil {
		a.sched = scheduler.New()
	}
	return a.sched
}

type headerSchedule struct {
	info os.FileInfo
	spec string
}

// Seed the header cache from successful scans only. A persisted Store may
// contain an old override, so never assume it holds an unmodified header.
func (a *App) rememberSchedules(scripts []config.ScriptMeta, overrides map[string]config.ScriptMeta, started time.Time) {
	entries := make(map[string]headerSchedule, len(scripts))
	for _, m := range scripts {
		ov := overrides[m.Path]
		if ov.ScheduleOverride || ov.Schedule != "" {
			continue
		}
		info, err := os.Stat(m.Path)
		if err == nil && info.Mode().IsRegular() && !info.ModTime().After(started) && info.ModTime().Unix() == m.UpdatedAt {
			entries[m.Path] = headerSchedule{info, m.Schedule}
		}
	}
	a.scheduleMu.Lock()
	defer a.scheduleMu.Unlock()
	if a.scheduleCache == nil {
		a.scheduleCache = entries
		return
	}
	for _, m := range scripts {
		delete(a.scheduleCache, m.Path)
	}
	for path, h := range entries {
		a.scheduleCache[path] = h
	}
}

// Coalesce asynchronous updates. Explicit ApplyAllSchedules remains synchronous.
func (a *App) requestSchedules() {
	a.mu.RLock()
	blocked := a.recoveryRequired
	a.mu.RUnlock()
	if blocked {
		return
	}
	a.timerMu.Lock()
	defer a.timerMu.Unlock()
	if a.scheduleClosed {
		return
	}
	if a.scheduleTimer != nil {
		a.scheduleTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(75*time.Millisecond, func() {
		a.scheduleMu.Lock()
		defer a.scheduleMu.Unlock()
		a.timerMu.Lock()
		current := timer == a.scheduleTimer
		if current {
			a.scheduleTimer = nil
		}
		a.timerMu.Unlock()
		if current {
			a.applySchedules()
		}
	})
	a.scheduleTimer = timer
}

func (a *App) cancelSchedules(closing bool) {
	a.timerMu.Lock()
	defer a.timerMu.Unlock()
	if closing {
		a.scheduleClosed = true
	}
	if a.scheduleTimer != nil {
		a.scheduleTimer.Stop()
		a.scheduleTimer = nil
	}
}

// ApplyAllSchedules registers/refreshes a job for every known script with a
// Schedule (override wins over scanned) and drops jobs no longer configured.
// Called at startup and after SaveScriptMeta.
func (a *App) ApplyAllSchedules() {
	a.scheduleMu.Lock()
	defer a.scheduleMu.Unlock()
	a.cancelSchedules(false)
	a.applySchedules()
}

func (a *App) applySchedules() {
	sch := a.ensureScheduler()
	if sch == nil {
		return
	}
	a.mu.RLock()
	overrideSchedules := make(map[string]string, len(a.cfg.OverrideMeta))
	for k, v := range a.cfg.OverrideMeta {
		if v.ScheduleOverride || v.Schedule != "" {
			overrideSchedules[k] = v.Schedule
		}
	}
	dirs := slices.Clone(a.cfg.Directories)
	st := a.store
	a.mu.RUnlock()

	existing := make(map[string]string)
	for _, j := range sch.List() {
		existing[j.ID] = j.Schedule
	}
	seen := make(map[string]bool)
	var paths []string
	if st != nil {
		paths = st.SchedulePaths()
	}
	next := make(map[string]headerSchedule, len(paths))
	defer func() { a.scheduleCache = next }()
	for _, path := range paths {
		spec, overridden := overrideSchedules[path]
		if overridden && spec == "" || !scanner.AuthorizedScript(path, dirs) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if !overridden {
			prev, ok := a.scheduleCache[path]
			if ok && os.SameFile(prev.info, info) && prev.info.Size() == info.Size() && prev.info.ModTime().Equal(info.ModTime()) {
				spec = prev.spec
			} else {
				spec = scanner.HeaderSchedule(path)
			}
			next[path] = headerSchedule{info, spec}
		}
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		if existing[path] == spec {
			seen[path] = true
			continue
		}
		epoch := a.scheduleEpoch
		if err := sch.Schedule(path, spec, func() {
			a.scheduleMu.Lock()
			current := epoch == a.scheduleEpoch && a.authorizedScript(path)
			pre := a.scriptPreScripts(path)
			a.scheduleMu.Unlock()
			if current {
				a.runWithPreScripts(nextRunID("sched", path), path, nil, pre, executor.NewBatchedEmitter(path, a.emit))
			}
		}); err == nil {
			seen[path] = true
		}
	}

	for _, j := range sch.List() {
		if !seen[j.ID] {
			sch.Remove(j.ID)
		}
	}
}

// ListSchedules returns the registered schedule jobs and their next fire time.
func (a *App) ListSchedules() []ScheduleInfo {
	sch := a.ensureScheduler()
	if sch == nil {
		return []ScheduleInfo{}
	}
	jobs := sch.List()
	out := make([]ScheduleInfo, 0, len(jobs))
	for _, j := range jobs {
		info := ScheduleInfo{Path: j.ID, Schedule: j.Schedule}
		if nr, _ := sch.NextRun(j.ID); !nr.IsZero() {
			info.NextRun = nr.Unix()
		}
		out = append(out, info)
	}
	return out
}

// RemoveSchedule unregisters a script's scheduler entry (does not change config).
func (a *App) RemoveSchedule(path string) {
	a.scheduleMu.Lock()
	defer a.scheduleMu.Unlock()
	a.mu.RLock()
	sch := a.sched
	a.mu.RUnlock()
	if sch != nil {
		sch.Remove(path)
	}
}

func (a *App) authorizedScript(path string) bool {
	a.mu.RLock()
	dirs := slices.Clone(a.cfg.Directories)
	blocked := a.shuttingDown || a.recoveryRequired
	a.mu.RUnlock()
	return !blocked && scanner.AuthorizedScript(path, dirs)
}
