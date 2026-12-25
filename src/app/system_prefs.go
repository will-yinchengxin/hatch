package app

import (
	"context"
	"fmt"
	"maps"

	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/workbench/executor"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

type StartupStatus struct {
	ConfigReadOnly   bool `json:"configReadOnly"`
	RecoveryRequired bool `json:"recoveryRequired"`
}

func (a *App) GetStartupStatus() StartupStatus {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return StartupStatus{ConfigReadOnly: a.configReadOnly, RecoveryRequired: a.recoveryRequired}
}

func (a *App) GetPreferences() config.Preferences {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.cfg == nil {
		return config.Preferences{}.Normalized()
	}
	return a.cfg.Preferences.Normalized()
}

func (a *App) SavePreferences(p config.Preferences) (config.Preferences, error) {
	p = p.Normalized()
	err := a.updateConfig(func(cfg *config.Config) error {
		cfg.Preferences = p
		return nil
	})
	if err != nil {
		return config.Preferences{}, err
	}
	return p, nil
}

func pickerOptions(title, defaultDir, filterLabel, patterns string) wailsRuntime.OpenDialogOptions {
	opts := wailsRuntime.OpenDialogOptions{Title: title}
	dir := fsutil.ExpandHome(defaultDir)
	if fsutil.DirExists(dir) {
		opts.DefaultDirectory = dir
	}
	if patterns != "" {
		opts.Filters = []wailsRuntime.FileFilter{{DisplayName: filterLabel, Pattern: patterns}}
	}
	return opts
}

func (a *App) PickDirectory(title, defaultDir string) (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("窗口尚未就绪")
	}
	return wailsRuntime.OpenDirectoryDialog(a.ctx, pickerOptions(title, defaultDir, "", ""))
}

func (a *App) PickFile(title, defaultDir, filterLabel, patterns string) (string, error) {
	if a.ctx == nil {
		return "", fmt.Errorf("窗口尚未就绪")
	}
	return wailsRuntime.OpenFileDialog(a.ctx, pickerOptions(title, defaultDir, filterLabel, patterns))
}

type BackgroundActivity struct {
	Schedules        int  `json:"schedules"`
	PendingReminders int  `json:"pendingReminders"`
	CaffeinateActive bool `json:"caffeinateActive"`
	RunningScripts   int  `json:"runningScripts"`
	HasActive        bool `json:"hasActive"`
}

func (a *App) GetBackgroundActivity() BackgroundActivity {
	a.mu.RLock()
	sch := a.sched
	services := maps.Clone(a.services)
	// Count each busy service once without waiting for its operation lock.
	for path := range a.serviceBusy {
		delete(services, path)
	}
	act := BackgroundActivity{
		CaffeinateActive: a.wakeActive,
		RunningScripts:   a.runningScripts + len(a.serviceBusy),
	}
	a.mu.RUnlock()

	if sch != nil {
		act.Schedules = len(sch.List())
	}
	act.PendingReminders = a.memoReminders.Pending()
	for _, sm := range services {
		if state, _ := sm.Status(); state == executor.StatusRunning {
			act.RunningScripts++
		}
	}
	act.HasActive = act.Schedules > 0 || act.PendingReminders > 0 || act.CaffeinateActive || act.RunningScripts > 0
	return act
}

func (a *App) QuitApp() {
	if a.forceQuit.CompareAndSwap(false, true) {
		a.quitRuntime(a.ctx)
	}
}

func (a *App) beforeClose(ctx context.Context) bool {
	if a.forceQuit.Load() {
		return false
	}
	if !a.closing.CompareAndSwap(false, true) {
		return true
	}
	defer a.closing.Store(false)
	switch a.GetPreferences().CloseBehavior {
	case "quit":
		return false
	case "hide":
		a.hideApp(ctx)
		return true
	}
	act := a.GetBackgroundActivity()
	if !act.HasActive || a.forceQuit.Load() {
		return false
	}
	wake := "未开启"
	if act.CaffeinateActive {
		wake = "已开启"
	}
	const hide, quit, cancel = "隐藏到后台", "仍要退出", "取消"
	answer, err := a.confirmClose(ctx, wailsRuntime.MessageDialogOptions{
		Type:          wailsRuntime.QuestionDialog,
		Title:         "Hatch 仍有后台活动",
		Message:       fmt.Sprintf("定时任务 %d 个，待提醒 %d 条，运行中脚本 %d 个，防休眠%s。\n退出后 Hatch 将停止调度和提醒。", act.Schedules, act.PendingReminders, act.RunningScripts, wake),
		Buttons:       []string{hide, quit, cancel},
		DefaultButton: hide,
		CancelButton:  cancel,
	})
	if err != nil || a.forceQuit.Load() {
		return true
	}
	switch answer {
	case hide:
		a.hideApp(ctx)
	case quit:
		return false
	}
	return true
}
