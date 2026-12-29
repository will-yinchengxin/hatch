package app

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"hatch/ai/llm"
	"hatch/ai/skills"
	"hatch/core/autostart"
	"hatch/core/config"
	"hatch/core/datadir"
	"hatch/core/fsutil"
	"hatch/core/strutil"
	"hatch/workbench/executor"
)

// ─── Config ──────────────────────────────────────────────────────────────────

// GetConfig returns the current application configuration.
func (a *App) GetConfig() *config.Config {
	if err := a.waitReady(); err != nil {
		return config.Default()
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.cfg == nil {
		return config.Default()
	}
	return a.cfg.Clone()
}

// ─── Data directory inventory ────────────────────────────────────────────────

// GetAppDataInventory returns every directory/file Hatch writes to, so the UI
// can show exactly what's on disk and offer cleanup.
func (a *App) GetAppDataInventory() []datadir.Entry {
	paths := a.GetAppDataPaths()
	ctx := a.runtimeContext()
	if ctx == nil {
		ctx = context.Background()
	}
	return datadir.InventoryContext(ctx, datadir.Locations{
		HatchDir:  fsutil.AppDataPath(),
		TraceDir:  paths.TraceLogDir,
		RunsDir:   executor.HistoryRoot(),
		SkillsDir: paths.SkillsDir,
		MemoFiles: a.memoFilesDir(),
	})
}

// CleanupDataDir cleans up generated data by key (traces / runs / pids /
// memo-files) and returns a short summary.
func (a *App) CleanupDataDir(key string) (string, error) {
	switch key {
	case "traces":
		if err := a.clearTraces(); err != nil {
			return "", err
		}
		return "AI 调用日志已全部清理。", nil
	case "runs":
		return executor.CleanHistory(), nil
	case "pids":
		return datadir.CleanStalePIDs(), nil
	case "memo-files":
		count, err := a.CleanupMemoFiles()
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("备忘录附件已清理 %d 个文件。", count), nil
	default:
		return "", fmt.Errorf("不支持的清理目标: %s", key)
	}
}

// ListRecentRunsSorted returns a flat list of newest runs across all scripts.
func (a *App) ListRecentRunsSorted(limit int) []executor.RunRecord {
	return executor.ListRecentRuns(limit)
}

// ─── Retention policy ────────────────────────────────────────────────────────

// RetentionView is the effective retention settings (defaults filled in).
type RetentionView struct {
	TraceRetainDays int `json:"traceRetainDays"`
	RunsRetainDays  int `json:"runsRetainDays"`
	RunsKeepPerName int `json:"runsKeepPerName"`
}

func (a *App) GetRetentionPolicy() RetentionView {
	if err := a.waitReady(); err != nil {
		return RetentionView{}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	v := RetentionView{
		TraceRetainDays: a.cfg.AI.TraceRetainDays,
		RunsRetainDays:  a.cfg.Retention.RunsRetainDays,
		RunsKeepPerName: a.cfg.Retention.RunsKeepPerName,
	}
	if v.TraceRetainDays <= 0 {
		v.TraceRetainDays = llm.DefaultTraceRetainDays
	}
	if v.RunsRetainDays <= 0 {
		v.RunsRetainDays = 14
	}
	if v.RunsKeepPerName <= 0 {
		v.RunsKeepPerName = 50
	}
	return v
}

// SaveRetentionPolicy persists new retention values and immediately applies them.
func (a *App) SaveRetentionPolicy(traceDays, runsDays, runsKeepPerName int) error {
	err := a.updateConfig(func(cfg *config.Config) error {
		cfg.AI.TraceRetainDays = traceDays
		cfg.Retention.RunsRetainDays = runsDays
		cfg.Retention.RunsKeepPerName = runsKeepPerName
		return nil
	})
	if err != nil {
		return err
	}
	go a.ApplyRetention()
	return nil
}

// ApplyRetention prunes AI traces, run history and (when enabled) memo
// attachments. Called on startup, hourly and after SaveRetentionPolicy.
func (a *App) ApplyRetention() {
	if err := a.waitReady(); err != nil {
		return
	}
	a.retentionMu.Lock()
	defer a.retentionMu.Unlock()
	a.mu.RLock()
	blocked := a.recoveryRequired || a.cfg.ReadOnlyError() != nil
	a.mu.RUnlock()
	if blocked {
		return
	} // Never prune using defaults from a failed load.
	v := a.GetRetentionPolicy()
	dir, err := a.traceDir()
	if err == nil {
		err = llm.PruneTraces(dir, v.TraceRetainDays)
	}
	if err != nil {
		slog.Warn("trace retention", "error", err)
	}
	executor.PruneHistory(v.RunsRetainDays, v.RunsKeepPerName)
	a.applyMemoRetention()
}

// ─── App data paths ──────────────────────────────────────────────────────────

// AppDataPaths holds all configurable directory paths.
type AppDataPaths struct {
	TraceLogDir      string `json:"traceLogDir"`
	TraceLogDirIsSet bool   `json:"traceLogDirIsSet"`
	SkillsDir        string `json:"skillsDir"`
	SkillsDirIsSet   bool   `json:"skillsDirIsSet"`
	DefaultTraceDir  string `json:"defaultTraceDir"`
	DefaultSkillsDir string `json:"defaultSkillsDir"`
}

// GetAppDataPaths returns current path configuration with effective values.
func (a *App) GetAppDataPaths() AppDataPaths {
	if err := a.waitReady(); err != nil {
		return AppDataPaths{}
	}
	a.mu.RLock()
	traceCfg := a.cfg.TraceLogDir
	skillsCfg := a.cfg.SkillsDir
	a.mu.RUnlock()

	defTrace := llm.DefaultTraceDir()
	defSkills := skills.DefaultDir()
	return AppDataPaths{
		TraceLogDir:      strutil.OrDefault(traceCfg, defTrace),
		TraceLogDirIsSet: traceCfg != "",
		SkillsDir:        strutil.OrDefault(skillsCfg, defSkills),
		SkillsDirIsSet:   skillsCfg != "",
		DefaultTraceDir:  defTrace,
		DefaultSkillsDir: defSkills,
	}
}

// SaveAppDataPaths saves custom directory overrides (empty string = reset to default).
func (a *App) SaveAppDataPaths(traceLogDir, skillsDir string) error {
	return a.updateConfig(func(cfg *config.Config) error {
		cfg.TraceLogDir = strings.TrimSpace(traceLogDir)
		cfg.SkillsDir = strings.TrimSpace(skillsDir)
		return nil
	})
}

// ─── Auto launch ─────────────────────────────────────────────────────────────

// GetAutoLaunchEnabled reports whether Hatch is configured to launch at login.
func (a *App) GetAutoLaunchEnabled() bool {
	return autostart.Enabled()
}

// SetAutoLaunchEnabled enables or disables Hatch auto-launch at login.
func (a *App) SetAutoLaunchEnabled(enabled bool) error {
	return a.updateExternal(func(cfg *config.Config, tx *externalEdit) error {
		if err := tx.changeEntry(autostart.Path(), func() error { return autostart.SetEnabled(enabled) }); err != nil {
			return err
		}
		cfg.AutoLaunch = enabled
		return nil
	})
}
