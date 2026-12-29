package app

import (
	"errors"
	"path/filepath"
	"slices"
	"time"

	"hatch/core/config"
	"hatch/workbench/executor"
	"hatch/workbench/scanner"
)

// ─── 工作台 · 脚本扫描与元信息 ───────────────────────────────────────────────

var errScanRecovery = errors.New("备份待恢复，暂停扫描及写入脚本缓存")

// ScanAll rescans every configured script directory and returns the full list.
func (a *App) ScanAll() ([]config.ScriptMeta, error) {
	return a.scanAll(a.emit)
}

func (a *App) scanAll(emit func(string, any)) ([]config.ScriptMeta, error) {
	if err := a.waitReady(); err != nil {
		return nil, err
	}
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	a.mu.RLock()
	if a.recoveryRequired {
		a.mu.RUnlock()
		return nil, errScanRecovery
	}
	dirs := make([]config.Directory, len(a.cfg.Directories))
	copy(dirs, a.cfg.Directories)
	overrides := config.CloneScriptMetas(a.cfg.OverrideMeta)
	a.mu.RUnlock()

	started := time.Now()
	var all []config.ScriptMeta
	var failures []error
	var warnings []map[string]string
	successes := 0
	failed := map[string]bool{}
	for _, d := range dirs {
		if !d.IsScriptDir {
			continue
		}
		scripts, err := scanner.ScanDir(d.Path, overrides)
		if err != nil {
			failures = append(failures, err)
			warnings = append(warnings, map[string]string{"directory": d.Path, "error": err.Error()})
			failed[filepath.Clean(d.Path)] = true
			continue
		}
		successes++
		all = append(all, scripts...)
	}
	scanned := all
	if a.store != nil {
		if len(failed) > 0 {
			for _, m := range a.store.All() {
				if failed[filepath.Dir(m.Path)] {
					all = append(all, m)
				}
			}
		}
		if successes > 0 || len(failures) == 0 {
			if err := a.store.Replace(all); err != nil {
				warnings = append(warnings, map[string]string{"error": err.Error()})
			}
		}
	}
	if len(failures) > 0 && successes == 0 && len(all) == 0 {
		return nil, errors.Join(failures...)
	}
	if len(warnings) > 0 {
		emit("workbench:scan-warning", warnings)
	}
	a.rememberSchedules(scanned, overrides, started)
	a.trackServices(all)
	a.requestSchedules()
	return all, nil
}

// GetScriptsByDir scans a single directory and returns its scripts in the
// user's saved order.
func (a *App) GetScriptsByDir(dirPath string) ([]config.ScriptMeta, error) {
	if err := a.waitReady(); err != nil {
		return nil, err
	}
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	a.mu.RLock()
	if a.recoveryRequired {
		a.mu.RUnlock()
		return nil, errScanRecovery
	}
	overrides := config.CloneScriptMetas(a.cfg.OverrideMeta)
	order := slices.Clone(a.cfg.ScriptOrders[dirPath])
	a.mu.RUnlock()

	started := time.Now()
	scripts, err := scanner.ScanDir(dirPath, overrides)
	if err != nil {
		return nil, err
	}
	if len(order) > 0 {
		scripts = scanner.ApplyOrder(scripts, order)
	}
	if a.store != nil {
		if err := a.store.ReplaceDir(dirPath, scripts); err != nil {
			return scripts, err
		}
	}
	a.rememberSchedules(scripts, overrides, started)
	a.reconcileServices(scripts, filepath.Clean(dirPath))
	a.requestSchedules()
	return scripts, nil
}

// SaveScriptMeta stores user-edited metadata into config.OverrideMeta and
// re-applies schedules (Schedule may have changed).
func (a *App) SaveScriptMeta(meta config.ScriptMeta) error {
	err := a.updateConfig(func(cfg *config.Config) error {
		if cfg.OverrideMeta == nil {
			cfg.OverrideMeta = make(map[string]config.ScriptMeta)
		}
		meta.ScheduleOverride = true
		cfg.OverrideMeta[meta.Path] = meta.Clone()
		return nil
	})
	if err != nil {
		return err
	}
	a.requestSchedules()
	return nil
}

// SetScriptFavorite pins or unpins a script without touching other overrides.
func (a *App) SetScriptFavorite(path string, favorite bool) error {
	return a.updateConfig(func(cfg *config.Config) error {
		if cfg.OverrideMeta == nil {
			cfg.OverrideMeta = make(map[string]config.ScriptMeta)
		}
		ov, ok := cfg.OverrideMeta[path]
		if !ok {
			ov = config.ScriptMeta{Path: path}
		}
		ov.Favorite = favorite
		cfg.OverrideMeta[path] = ov
		return nil
	})
}

// DeleteScriptMeta removes a user override so auto-detection resumes.
func (a *App) DeleteScriptMeta(path string) error {
	if err := a.updateConfig(func(cfg *config.Config) error {
		if ov, ok := cfg.OverrideMeta[path]; ok && ov.Favorite {
			cfg.OverrideMeta[path] = config.ScriptMeta{Path: path, Favorite: true}
		} else {
			delete(cfg.OverrideMeta, path)
		}
		return nil
	}); err != nil {
		return err
	}
	a.requestSchedules()
	return nil
}

// SaveScriptOrder persists the display order for scripts in a directory.
func (a *App) SaveScriptOrder(dirPath string, paths []string) error {
	return a.updateConfig(func(cfg *config.Config) error {
		if cfg.ScriptOrders == nil {
			cfg.ScriptOrders = make(map[string][]string)
		}
		cfg.ScriptOrders[dirPath] = slices.Clone(paths)
		return nil
	})
}

// trackServices creates a ServiceManager for every newly seen service script.
func (a *App) trackServices(scripts []config.ScriptMeta) { a.reconcileServices(scripts, "") }

func (a *App) reconcileServices(scripts []config.ScriptMeta, dir string) {
	keep := make(map[string]bool)
	for _, m := range scripts {
		if m.Type == config.TypeService {
			keep[m.Path] = true
		}
	}
	// ServiceAction marks pending launches before releasing mu. Do PID I/O outside mu.
	for path, sm := range a.serviceSnapshot() {
		if keep[path] || dir != "" && filepath.Dir(path) != dir {
			continue
		}
		a.mu.RLock()
		epoch := a.serviceEpoch
		busy := a.serviceBusy[path] > 0
		a.mu.RUnlock()
		if busy {
			continue
		}
		if status, _ := sm.Status(); status == executor.StatusStopped {
			a.mu.Lock()
			if a.serviceEpoch == epoch && a.services[path] == sm {
				delete(a.services, path)
			}
			a.mu.Unlock()
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range scripts {
		if s.Type != config.TypeService {
			continue
		}
		if sm, ok := a.services[s.Path]; ok {
			_, scriptPid := executor.SplitPidFile(s.PidFile)
			sm.Configure(s.Commands, scriptPid) // commands / pid file may change between scans
		} else {
			a.services[s.Path] = a.newServiceManager(s)
		}
	}
}

// newServiceManager builds a ServiceManager from script metadata: detected
// commands decide which action words reach the script, and a pid file outside
// /tmp/hatch is treated as the script's own.
func (a *App) newServiceManager(s config.ScriptMeta) *executor.ServiceManager {
	hatchPid, scriptPid := executor.SplitPidFile(s.PidFile)
	sm := executor.NewServiceManager(s.Path, hatchPid, executor.NewBatchedEmitter(s.Path, a.emit))
	sm.Configure(s.Commands, scriptPid)
	return sm
}

// scriptMetas returns the user override (if any) and the last scanned meta
// (if any) for path. Per-field precedence is decided by each caller.
func (a *App) scriptMetas(path string) (override config.ScriptMeta, hasOverride bool, scanned config.ScriptMeta, hasScanned bool) {
	a.waitReady()
	a.mu.RLock()
	override, hasOverride = a.cfg.OverrideMeta[path]
	override = override.Clone()
	st := a.store
	a.mu.RUnlock()
	if st != nil {
		scanned, hasScanned = st.Get(path)
	}
	return
}
