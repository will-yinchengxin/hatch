package app

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync/atomic"
	"time"

	"hatch/core/macos"
	"hatch/workbench/executor"
)

// ─── 工作台 · 运行脚本与服务 ─────────────────────────────────────────────────

var runSequence atomic.Uint64

func nextRunID(kind, path string) string {
	return fmt.Sprintf("%s:%d-%d:%s", kind, time.Now().UnixNano(), runSequence.Add(1), path)
}

// RunScript launches a oneshot script in a goroutine. Progress and result
// arrive via executor:logs / executor:done / executor:status events. When the
// script has PreScripts configured, they run sequentially first.
func (a *App) RunScript(id, path string, args []string) {
	a.RunWithPreScripts(id, path, args, a.scriptPreScripts(path))
}

// RunWithPreScripts executes pre-scripts in order, then the target. Each
// pre-script must exit 0; a "[hatch] pre: " log line marks every step.
func (a *App) RunWithPreScripts(id, path string, args []string, preScripts []string) {
	if err := a.waitReady(); err != nil {
		return
	}
	if id == "" || id == path {
		id = nextRunID("manual", path)
	}
	go a.runWithPreScripts(id, path, args, preScripts, executor.NewBatchedEmitter(path, a.emit))
}

func (a *App) runWithPreScripts(id, path string, args []string, preScripts []string, em *executor.Emitter) {
	// Admission and shutdown share a.mu so Wait can never race a new Add.
	a.mu.Lock()
	if a.shuttingDown || a.recoveryRequired {
		a.mu.Unlock()
		em.Done(id, -1)
		em.Status(id, "error")
		return
	}
	if a.runCtx == nil {
		a.runCtx, a.cancelRuns = context.WithCancel(context.Background())
	}
	ctx := a.runCtx
	a.runs.Add(1)
	a.runningScripts++
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.runningScripts--
		a.mu.Unlock()
		a.runs.Done()
	}()
	preEmitter := executor.NewEmitter(func(event string, payload any) {
		if log, ok := payload.(executor.LogEvent); ok {
			em.Log(id, log.Line, log.Stream)
		}
	})
	started := false
	for _, pre := range preScripts {
		pre = strings.TrimSpace(pre)
		if pre == "" {
			continue
		}
		if !a.authorizedScript(pre) {
			em.Log(id, "[hatch] 未授权的前置脚本: "+pre, "stderr")
			em.Done(id, 99)
			em.Status(id, "error")
			return
		}
		if !started {
			em.Status(id, "running")
			started = true
		}
		em.Log(id, "[hatch] pre: "+pre, "stdout")
		res, err := executor.RunOneshotContext(ctx, pre, pre, nil, a.scriptEnv(pre), preEmitter, nil)
		if err != nil || res == nil || res.ExitCode != 0 {
			code := -1
			if res != nil {
				code = res.ExitCode
			}
			em.Log(id, fmt.Sprintf("[hatch] pre failed: %s (exit %d)", pre, code), "stderr")
			em.Done(id, 99)
			em.Status(id, "error")
			return
		}
	}
	_, _ = executor.RunOneshotContext(ctx, id, path, args, a.scriptEnv(path), em, a.notifyHook(path))
}

// ServiceAction executes start / stop / restart on a service script.
func (a *App) ServiceAction(path, action string, args []string) error {
	if err := a.waitReady(); err != nil {
		return err
	}
	override, hasOv, scanned, _ := a.scriptMetas(path)
	meta := scanned
	if hasOv && len(override.Commands) > 0 {
		meta.Commands = override.Commands
	}
	if hasOv && override.PidFile != "" {
		meta.PidFile = override.PidFile
	}
	meta.Path = path
	a.mu.Lock()
	if a.serviceBusy == nil {
		a.serviceBusy = map[string]int{}
	}
	a.serviceBusy[path]++
	a.serviceEpoch++
	defer func() {
		a.mu.Lock()
		a.serviceBusy[path]--
		if a.serviceBusy[path] == 0 {
			delete(a.serviceBusy, path)
		}
		a.mu.Unlock()
	}()
	sm, ok := a.services[path]
	if !ok {
		sm = a.newServiceManager(meta)
		a.services[path] = sm
	} else if meta.PidFile != "" || len(meta.Commands) > 0 {
		_, scriptPid := executor.SplitPidFile(meta.PidFile)
		sm.Configure(meta.Commands, scriptPid)
	}
	a.mu.Unlock()

	env := a.scriptEnv(path)
	switch action {
	case "start":
		return sm.StartWithEnv(args, env)
	case "stop":
		return sm.Stop()
	case "restart":
		return sm.RestartWithEnv(args, env)
	case "status", "reload":
		return sm.RunAction(action, env)
	default:
		return fmt.Errorf("unknown action: %s", action)
	}
}

// Copy membership under the app lock so PID file I/O runs outside it.
// Service managers synchronize their own state.
func (a *App) serviceSnapshot() map[string]*executor.ServiceManager {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return maps.Clone(a.services)
}

// GetAllServiceStatuses returns path → "running"|"stopped" for all tracked services.
func (a *App) GetAllServiceStatuses() map[string]string {
	a.waitReady()
	services := a.serviceSnapshot()
	out := make(map[string]string, len(services))
	for path, sm := range services {
		status, _ := sm.Status()
		out[path] = string(status)
	}
	return out
}

// ─── Run history ─────────────────────────────────────────────────────────────

// ListRuns returns archived run records for a script (newest first).
func (a *App) ListRuns(path string) ([]executor.RunRecord, error) {
	return executor.ListRuns(path)
}

// GetRunLog returns the full log file contents for one archived run.
func (a *App) GetRunLog(path, runID string) (string, error) {
	return executor.GetRunLog(path, runID)
}

// DeleteRun removes one archived run.
func (a *App) DeleteRun(path, runID string) error {
	return executor.DeleteRun(path, runID)
}

// ─── Per-script run settings (override > scanned) ────────────────────────────

// scriptPreScripts returns the configured pre-script chain for a path.
func (a *App) scriptPreScripts(path string) []string {
	ov, hasOv, scanned, _ := a.scriptMetas(path)
	if hasOv && len(ov.PreScripts) > 0 {
		return append([]string(nil), ov.PreScripts...)
	}
	if len(scanned.PreScripts) > 0 {
		return append([]string(nil), scanned.PreScripts...)
	}
	return nil
}

// scriptEnv returns the per-script env map.
func (a *App) scriptEnv(path string) map[string]string {
	ov, hasOv, scanned, _ := a.scriptMetas(path)
	src := scanned.Env
	if hasOv && len(ov.Env) > 0 {
		src = ov.Env
	}
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// notifyHook returns a callback that sends a macOS notification after a
// oneshot finishes, or nil when the script meta has NotifyOnDone=false.
func (a *App) notifyHook(path string) func(exitCode int, durationMs int64) {
	ov, hasOv, scanned, hasScanned := a.scriptMetas(path)
	notify, name := false, ""
	if hasOv {
		notify, name = ov.NotifyOnDone, ov.Name
	}
	if !notify && hasScanned {
		notify = scanned.NotifyOnDone
		if name == "" {
			name = scanned.Name
		}
	}
	if !notify {
		return nil
	}
	if name == "" {
		name = path
	}
	return func(exitCode int, durationMs int64) {
		msg := fmt.Sprintf("✓ 完成 (%dms)", durationMs)
		if exitCode != 0 {
			msg = fmt.Sprintf("✗ 退出码 %d (%dms)", exitCode, durationMs)
		}
		macos.Notify("Hatch: "+name, msg)
	}
}

func (a *App) GetRunLogChunk(scriptPath, runID string, offset int64, limit int) (executor.LogChunk, error) {
	return executor.GetRunLogChunk(scriptPath, runID, offset, limit)
}
