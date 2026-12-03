package app

import (
	"hatch/core/config"
	"hatch/workbench/executor"
	"hatch/workbench/scanner"
	"slices"
)

// ─── 工作台 · 脚本扫描与元信息 ───────────────────────────────────────────────

// ScanAll rescans every configured script directory and returns the full list.
func (a *App) ScanAll() ([]config.ScriptMeta, error) {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	a.mu.RLock()
	dirs := make([]config.Directory, len(a.cfg.Directories))
	copy(dirs, a.cfg.Directories)
	overrides := config.CloneScriptMetas(a.cfg.OverrideMeta)
	a.mu.RUnlock()

	var all []config.ScriptMeta
	for _, d := range dirs {
		if !d.IsScriptDir {
			continue
		}
		scripts, err := scanner.ScanDir(d.Path, overrides)
		if err != nil {
			continue
		}
		all = append(all, scripts...)
	}
	a.trackServices(all)

	if a.store != nil {
		_ = a.store.Replace(all)
	}
	go a.ApplyAllSchedules()
	return all, nil
}

// GetScriptsByDir scans a single directory and returns its scripts in the
// user's saved order.
func (a *App) GetScriptsByDir(dirPath string) ([]config.ScriptMeta, error) {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	a.mu.RLock()
	overrides := config.CloneScriptMetas(a.cfg.OverrideMeta)
	order := slices.Clone(a.cfg.ScriptOrders[dirPath])
	a.mu.RUnlock()

	scripts, err := scanner.ScanDir(dirPath, overrides)
	if err != nil {
		return nil, err
	}
	if len(order) > 0 {
		scripts = scanner.ApplyOrder(scripts, order)
	}
	a.trackServices(scripts)

	if a.store != nil {
		for _, s := range scripts {
			_ = a.store.UpdateMeta(s)
		}
	}
	go a.ApplyAllSchedules()
	return scripts, nil
}

// SaveScriptMeta stores user-edited metadata into config.OverrideMeta and
// re-applies schedules (Schedule may have changed).
func (a *App) SaveScriptMeta(meta config.ScriptMeta) error {
	a.mu.Lock()
	if a.cfg.OverrideMeta == nil {
		a.cfg.OverrideMeta = make(map[string]config.ScriptMeta)
	}
	meta.ScheduleOverride = true
	a.cfg.OverrideMeta[meta.Path] = meta.Clone()
	err := a.cfg.Save()
	a.mu.Unlock()
	if err != nil {
		return err
	}
	go a.ApplyAllSchedules()
	return nil
}

// SetScriptFavorite pins or unpins a script without touching other overrides.
func (a *App) SetScriptFavorite(path string, favorite bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.OverrideMeta == nil {
		a.cfg.OverrideMeta = make(map[string]config.ScriptMeta)
	}
	ov, ok := a.cfg.OverrideMeta[path]
	if !ok {
		ov = config.ScriptMeta{Path: path}
	}
	ov.Favorite = favorite
	a.cfg.OverrideMeta[path] = ov
	return a.cfg.Save()
}

// DeleteScriptMeta removes a user override so auto-detection resumes.
func (a *App) DeleteScriptMeta(path string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ov, ok := a.cfg.OverrideMeta[path]; ok && ov.Favorite {
		a.cfg.OverrideMeta[path] = config.ScriptMeta{Path: path, Favorite: true}
	} else {
		delete(a.cfg.OverrideMeta, path)
	}
	if err := a.cfg.Save(); err != nil {
		return err
	}
	go a.ApplyAllSchedules()
	return nil
}

// SaveScriptOrder persists the display order for scripts in a directory.
func (a *App) SaveScriptOrder(dirPath string, paths []string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.ScriptOrders == nil {
		a.cfg.ScriptOrders = make(map[string][]string)
	}
	a.cfg.ScriptOrders[dirPath] = slices.Clone(paths)
	return a.cfg.Save()
}

// trackServices creates a ServiceManager for every newly seen service script.
func (a *App) trackServices(scripts []config.ScriptMeta) {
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
	sm := executor.NewServiceManager(s.Path, hatchPid, executor.NewEmitter(a.emit))
	sm.Configure(s.Commands, scriptPid)
	return sm
}

// scriptMetas returns the user override (if any) and the last scanned meta
// (if any) for path. Per-field precedence is decided by each caller.
func (a *App) scriptMetas(path string) (override config.ScriptMeta, hasOverride bool, scanned config.ScriptMeta, hasScanned bool) {
	a.mu.RLock()
	override, hasOverride = a.cfg.OverrideMeta[path]
	override = override.Clone()
	st := a.store
	a.mu.RUnlock()
	if st != nil {
		for _, s := range st.All() {
			if s.Path == path {
				return override, hasOverride, s, true
			}
		}
	}
	return override, hasOverride, config.ScriptMeta{}, false
}
