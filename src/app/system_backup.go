package app

import (
	"errors"
	"fmt"

	"hatch/ai/skills"
	"hatch/core/backup"
	"hatch/core/config"
	"hatch/core/strutil"
	"hatch/workbench/executor"
	"hatch/workbench/store"
)

// ExportBackup writes a private ZIP with Hatch data to targetDir (default ~/Desktop).
func (a *App) ExportBackup(targetDir string) (backup.Result, error) {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	return backup.Export(targetDir, a.GetAppDataPaths().SkillsDir, a.memoFilesDir())
}

// ImportBackup restores Hatch data and refreshes cached state and timers.
func (a *App) ImportBackup(zipPath string) (string, error) {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	a.mcpOpMu.Lock()
	defer a.mcpOpMu.Unlock()
	a.hookOpMu.Lock()
	defer a.hookOpMu.Unlock()
	a.scheduleMu.Lock()
	defer a.scheduleMu.Unlock()

	skillsDir := a.GetAppDataPaths().SkillsDir
	memoDir := a.memoFilesDir()
	st, err := a.ensureMemoStore()
	if err != nil {
		return "", err
	}

	a.memoReminderMu.Lock()
	defer a.memoReminderMu.Unlock()
	a.mu.Lock()
	a.memoMu.Lock()
	restored, restoreErr := st.Restore(memoDir, func() (int, error) {
		return backup.Import(zipPath, skillsDir, memoDir)
	})
	if restored > 0 {
		a.stopMemoTimersLocked()
	}
	a.memoMu.Unlock()
	var reloadErr error
	if restored > 0 {
		reloadErr = a.reloadBackupLocked()
	}
	a.mu.Unlock()

	if restored > 0 {
		a.applySchedules()
		a.ScheduleMemoReminders()
	}
	if err := errors.Join(restoreErr, reloadErr); err != nil {
		return "", fmt.Errorf("已恢复 %d 个文件: %w", restored, err)
	}
	return fmt.Sprintf("已恢复 %d 个文件，数据和定时任务已刷新。", restored), nil
}

// Paths for imported trees are chosen from the active configuration before
// reading the archive. Keep those paths active so restored files remain visible.
func (a *App) reloadBackupLocked() error {
	cfg, cfgErr := config.Load()
	if cfgErr == nil {
		if strutil.OrDefault(cfg.SkillsDir, skills.DefaultDir()) != strutil.OrDefault(a.cfg.SkillsDir, skills.DefaultDir()) ||
			resolvedMemoFilesDir(cfg.Memo.FilesDir) != resolvedMemoFilesDir(a.cfg.Memo.FilesDir) {
			cfg.SkillsDir = a.cfg.SkillsDir
			cfg.Memo.FilesDir = a.cfg.Memo.FilesDir
			cfgErr = cfg.Save()
		}
		a.cfg = cfg
		a.syncHostAlertsLocked()
	}

	st, storeErr := store.New()
	if storeErr == nil {
		a.store = st
		services := make(map[string]*executor.ServiceManager)
		for _, script := range st.All() {
			if script.Type != config.TypeService {
				continue
			}
			manager := a.services[script.Path]
			if manager == nil {
				manager = a.newServiceManager(script)
			} else {
				_, scriptPID := executor.SplitPidFile(script.PidFile)
				manager.Configure(script.Commands, scriptPID)
			}
			services[script.Path] = manager
		}
		a.services = services
	}
	return errors.Join(cfgErr, storeErr)
}
