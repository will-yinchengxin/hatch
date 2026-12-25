package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"hatch/ai/skills"
	"hatch/core/backup"
	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/core/strutil"
	"hatch/memo"
	"hatch/workbench/executor"
	"hatch/workbench/scanner"
	"hatch/workbench/store"
)

// ExportBackup writes a private ZIP with Hatch data to targetDir (default ~/Desktop).
func (a *App) ExportBackup(targetDir string) (backup.Result, error) {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	st, err := a.ensureMemoStore()
	if err != nil {
		return backup.Result{}, err
	}
	var result backup.Result
	err = st.WithSnapshot(func() error {
		var e error
		result, e = backup.Export(targetDir, a.GetAppDataPaths().SkillsDir, a.memoFilesDir())
		return e
	})
	return result, err
}

// ImportBackup restores Hatch data and refreshes cached state and timers.
func (a *App) ImportBackup(zipPath string) (string, error) {
	skillsDir, memoDir := a.GetAppDataPaths().SkillsDir, a.memoFilesDir()
	plan, err := backup.Prepare(zipPath, skillsDir, memoDir)
	if err != nil {
		return "", err
	}
	defer plan.Close()
	if plan.Empty() {
		return "", fmt.Errorf("备份中没有可恢复的文件")
	}
	cfg := config.Default()
	if err := plan.Validate("config.json", cfg); err != nil {
		return "", err
	}
	var data memo.Data
	if err := plan.Validate("memos.json", &data); err != nil {
		return "", err
	}
	if plan.Has("memos.json") {
		if err := data.Rebase(memoDir); err != nil {
			return "", err
		}
		if err := plan.StageJSON("memos.json", data); err != nil {
			return "", err
		}
	}
	var scripts backupScripts
	if err := plan.Validate("scripts.json", &scripts); err != nil {
		return "", err
	}
	a.retentionMu.Lock()
	defer a.retentionMu.Unlock()
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	a.mcpOpMu.Lock()
	defer a.mcpOpMu.Unlock()
	a.hookOpMu.Lock()
	defer a.hookOpMu.Unlock()
	a.scheduleMu.Lock()
	defer a.scheduleMu.Unlock()

	st, err := a.ensureMemoStore()
	if err != nil {
		return "", err
	}

	a.configMu.Lock()
	defer a.configMu.Unlock()
	a.mu.RLock()
	recovering := a.recoveryRequired
	matches := !a.shuttingDown && skillsDir == strutil.OrDefault(a.cfg.SkillsDir, skills.DefaultDir()) && memoDir == resolvedMemoFilesDir(a.cfg.Memo.FilesDir)
	a.mu.RUnlock()
	if !matches {
		return "", fmt.Errorf("应用正在退出或恢复目录已更改，请重试")
	}
	// Check the original archive before staging can add a synthetic config.
	if recovering && !(plan.Has("config.json") && plan.Has("scripts.json") && plan.Has("memos.json")) {
		return "", fmt.Errorf("备份待恢复，请导入含配置、脚本缓存和备忘录的完整备份")
	}
	if err := a.stageWorkbench(plan, cfg, scripts); err != nil {
		return "", err
	}
	return a.commitBackup(st, plan.CommitChecked)
}

type backupScripts struct {
	Scripts []config.ScriptMeta `json:"scripts"`
}

// Archives cannot grant execution privileges. Keep only directories authorized
// both before and after import. Explicit empty overrides also suppress headers
// on the next scan/startup, until the user edits or resets the schedule.
func (a *App) stageWorkbench(plan *backup.Prepared, cfg *config.Config, scripts backupScripts) error {
	hasConfig, hasScripts := plan.Has("config.json"), plan.Has("scripts.json")
	if !hasConfig && !hasScripts {
		return nil
	}
	previous := a.GetConfig()
	if !hasConfig {
		if err := previous.ReadOnlyError(); err != nil {
			return err
		}
		cfg = previous
	}
	cfg.SkillsDir = previous.SkillsDir
	cfg.Memo.FilesDir = previous.Memo.FilesDir
	cfg.TraceLogDir = previous.TraceLogDir
	allowed := map[string]bool{}
	for _, d := range previous.Directories {
		if d.IsScriptDir {
			allowed[filepath.Clean(d.Path)] = true
		}
	}
	for i, d := range cfg.Directories {
		if !allowed[filepath.Clean(d.Path)] {
			cfg.Directories[i].IsScriptDir = false
		}
	}
	valid := func(path string) bool { return scanner.AuthorizedScript(path, cfg.Directories) }
	sanitize := func(m *config.ScriptMeta) {
		m.Schedule = ""
		m.ScheduleOverride = true
		m.PreScripts = slices.DeleteFunc(m.PreScripts, func(path string) bool { return !valid(path) })
	}
	if cfg.OverrideMeta == nil {
		cfg.OverrideMeta = map[string]config.ScriptMeta{}
	}
	disable := func(path string) {
		ov := cfg.OverrideMeta[path]
		ov.Path, ov.Schedule, ov.ScheduleOverride = path, "", true
		cfg.OverrideMeta[path] = ov
	}
	if hasConfig {
		for path, m := range cfg.OverrideMeta {
			if !valid(path) || (m.Path != "" && m.Path != path) {
				delete(cfg.OverrideMeta, path)
				continue
			}
			m.Path = path
			sanitize(&m)
			cfg.OverrideMeta[path] = m
		}
		// The archive cache can be empty, incomplete or absent. Inspect only
		// authorized regular scripts, never a link or FIFO from the directory.
		for _, d := range cfg.Directories {
			if !d.IsScriptDir {
				continue
			}
			if err := fsutil.CheckDirPath(d.Path); err != nil {
				return err
			}
			entries, err := os.ReadDir(d.Path)
			if err != nil {
				return fmt.Errorf("无法核对脚本调度 %s: %w", d.Path, err)
			}
			for _, entry := range entries {
				path := filepath.Join(d.Path, entry.Name())
				if valid(path) && scanner.HeaderSchedule(path) != "" {
					disable(path)
				}
			}
		}
	}
	if hasScripts {
		// Cache-only imports merge by path so unrelated jobs stay registered.
		var staged backupScripts
		if !hasConfig && a.store != nil {
			staged.Scripts = a.store.All()
		}
		index := make(map[string]int, len(staged.Scripts))
		for i, m := range staged.Scripts {
			index[m.Path] = i
		}
		for _, m := range scripts.Scripts {
			if !valid(m.Path) {
				continue
			}
			i, exists := index[m.Path]
			if exists && reflect.DeepEqual(staged.Scripts[i], m) {
				continue
			}
			sanitize(&m)
			disable(m.Path)
			if exists {
				staged.Scripts[i] = m
			} else {
				index[m.Path] = len(staged.Scripts)
				staged.Scripts = append(staged.Scripts, m)
			}
		}
		if err := plan.StageJSON("scripts.json", staged); err != nil {
			return err
		}
	}
	return plan.StageJSON("config.json", cfg)
}

func recoveryMarkerPath() string { return fsutil.AppDataPath("recovery-required.json") }

func writeRecoveryMarker(count int, cause error) error {
	path := recoveryMarkerPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		At       time.Time `json:"at"`
		Failures int       `json:"failures"`
		Summary  string    `json:"summary"`
	}{time.Now().UTC(), count, cause.Error()})
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(path, data, 0600)
}

// Called under scheduleMu and configMu. No new scheduler callback can pass
// admission during the switch. A failed reload participates in the rollback.
func (a *App) commitBackup(st *memo.Store, commit func(func() error) (backup.CommitResult, error)) (string, error) {
	a.mu.RLock()
	recovering := a.recoveryRequired
	a.mu.RUnlock()
	var result backup.CommitResult
	var restoreErr error
	var cfg *config.Config
	var cache *store.Store
	a.memoReminders.RestoreAfter(st, a.memoReminderCallback(st), func() (bool, bool) {
		restoreErr = st.Restore(func(loadMemo func() error) error {
			var err error
			result, err = commit(func() error {
				var loadErr error
				if cfg, loadErr = config.Load(); loadErr != nil {
					return loadErr
				}
				if cache, loadErr = store.ReloadStrict(); loadErr != nil {
					return loadErr
				}
				if err := loadMemo(); err != nil {
					return err
				}
				// Last checked step, while all undo files are still available.
				if recovering {
					if err := os.Remove(recoveryMarkerPath()); err != nil && !os.IsNotExist(err) {
						return fmt.Errorf("清除恢复标记失败: %w", err)
					}
				}
				return nil
			})
			if result.State == backup.RecoveryRequired {
				return errors.Join(memo.ErrRecoveryRequired, err)
			}
			if err != nil {
				return err
			}
			if result.State != backup.Committed || cfg == nil || cache == nil {
				return fmt.Errorf("恢复未完整提交")
			}
			a.publishBackup(cfg, cache)
			return nil
		})
		if result.State == backup.RecoveryRequired {
			if err := writeRecoveryMarker(result.Count, restoreErr); err != nil {
				restoreErr = errors.Join(restoreErr, fmt.Errorf("恢复标记写入失败，重启前请先人工恢复: %w", err))
			}
			a.cancelSchedules(false)
			a.mu.Lock()
			a.recoveryRequired = true
			if a.sched != nil {
				a.sched.Stop()
			}
			a.mu.Unlock()
			return false, true
		}
		return restoreErr == nil, false
	})
	if result.State == backup.RecoveryRequired {
		return "", fmt.Errorf("备份回滚不完整，需人工恢复，已停用调度与提醒，保留恢复文件: %w", restoreErr)
	}
	if restoreErr != nil {
		return "", fmt.Errorf("恢复失败，已回滚: %w", restoreErr)
	}
	a.applySchedules()
	return fmt.Sprintf("已恢复 %d 个文件。导入的定时任务已停用，请重新确认。", result.Count), nil
}

func (a *App) publishBackup(cfg *config.Config, st *store.Store) {
	a.cancelSchedules(false)
	a.scheduleCache = nil
	a.scheduleEpoch++
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sched != nil {
		a.sched.Stop()
	}
	a.cfg = cfg
	a.configReadOnly = false
	a.recoveryRequired = false
	a.store = st
	a.syncHostAlertsLocked()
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
