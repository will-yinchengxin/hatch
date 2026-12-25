package app

import (
	"fmt"

	"hatch/core/config"
)

// ─── 界面模块开关 ────────────────────────────────────────────────────────────
//
// Which top-level tabs (工作台 / AI / VPN / 备忘录 / 主机) are shown is controlled by
// the "modules" object in config.json. Hiding a module only hides its UI;
// background behavior (schedules, memo reminders, retention) keeps running.

// GetModuleSettings re-reads "modules" from config.json (so edits made in an
// external editor apply on the next refresh/focus) and returns the effective
// visibility. At least one module is always visible.
func (a *App) GetModuleSettings() config.Modules {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	a.mu.RLock()
	if a.recoveryRequired {
		defer a.mu.RUnlock()
		return a.cfg.Modules.Normalized()
	}
	before := a.cfg
	a.mu.RUnlock()
	mods, err := config.LoadModules()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		return a.cfg.Modules.Normalized()
	}
	// A config commit may have loaded the modules again while this read ran.
	if a.cfg == before {
		a.cfg.Modules = mods
		a.modulesEpoch++
	}
	return mods.Normalized()
}

func (a *App) SaveModuleSettings(m config.Modules) (config.Modules, error) {
	// Use restore's lock order. A refresh cannot publish an older disk read
	// between the explicit write and its publication.
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	a.configMu.Lock()
	defer a.configMu.Unlock()
	a.mu.RLock()
	if a.recoveryRequired {
		a.mu.RUnlock()
		return config.Modules{}, fmt.Errorf("备份待恢复，暂停写入配置")
	}
	snapshot, err := a.cfg.Snapshot()
	a.mu.RUnlock()
	if err != nil {
		return config.Modules{}, err
	}
	saved, err := config.SaveModulesSnapshot(snapshot, m)
	if err != nil {
		return config.Modules{}, err
	}
	a.mu.Lock()
	a.cfg.Modules = saved
	a.modulesEpoch++
	a.mu.Unlock()
	return saved, nil
}
