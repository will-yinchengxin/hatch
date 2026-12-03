package app

import (
	"os"
	"strings"

	"hatch/core/config"
	"hatch/workbench/scanner"
	"hatch/workbench/scheduler"
)

// ─── 工作台 · 定时任务 ───────────────────────────────────────────────────────

// ScheduleInfo describes a registered schedule job and its next fire time.
type ScheduleInfo struct {
	Path     string `json:"path"`
	Schedule string `json:"schedule"`
	NextRun  int64  `json:"nextRun"` // unix seconds; 0 if unknown
}

// ensureScheduler lazily creates the scheduler.
func (a *App) ensureScheduler() *scheduler.Scheduler {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.shuttingDown {
		return nil
	}
	if a.sched == nil {
		a.sched = scheduler.New()
	}
	return a.sched
}

// ApplyAllSchedules registers/refreshes a job for every known script with a
// Schedule (override wins over scanned) and drops jobs no longer configured.
// Called at startup and after SaveScriptMeta.
func (a *App) ApplyAllSchedules() {
	a.scheduleMu.Lock()
	defer a.scheduleMu.Unlock()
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
	st := a.store
	a.mu.RUnlock()

	existing := make(map[string]string)
	for _, j := range sch.List() {
		existing[j.ID] = j.Schedule
	}
	seen := make(map[string]bool)
	var scripts []config.ScriptMeta
	if st != nil {
		scripts = st.All()
	}
	for _, m := range scripts {
		path := m.Path
		spec, overridden := overrideSchedules[path]
		if !overridden {
			spec = scanner.HeaderSchedule(path)
		} else if spec != "" {
			if info, err := os.Stat(path); err != nil || info.IsDir() {
				continue
			}
		}
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		if existing[path] == spec {
			seen[path] = true
			continue
		}
		if err := sch.Schedule(path, spec, func() {
			a.mu.RLock()
			stopping := a.shuttingDown
			a.mu.RUnlock()
			if !stopping {
				a.RunScript(path, path, nil)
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
