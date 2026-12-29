package app

import (
	"context"
	"fmt"
	"maps"
	"sync"
	"time"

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
	if err := a.waitReady(); err != nil {
		return StartupStatus{ConfigReadOnly: true}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return StartupStatus{ConfigReadOnly: a.configReadOnly, RecoveryRequired: a.recoveryRequired}
}

func (a *App) GetPreferences() config.Preferences {
	a.waitReady()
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
	ctx := a.runtimeContext()
	if ctx == nil {
		return "", fmt.Errorf("窗口尚未就绪")
	}
	return wailsRuntime.OpenDirectoryDialog(ctx, pickerOptions(title, defaultDir, "", ""))
}

func (a *App) PickFile(title, defaultDir, filterLabel, patterns string) (string, error) {
	ctx := a.runtimeContext()
	if ctx == nil {
		return "", fmt.Errorf("窗口尚未就绪")
	}
	return wailsRuntime.OpenFileDialog(ctx, pickerOptions(title, defaultDir, filterLabel, patterns))
}

type BackgroundActivity struct {
	Schedules        int  `json:"schedules"`
	PendingReminders int  `json:"pendingReminders"`
	CaffeinateActive bool `json:"caffeinateActive"`
	RunningScripts   int  `json:"runningScripts"`
	HasActive        bool `json:"hasActive"`
}

func (a *App) GetBackgroundActivity() BackgroundActivity {
	a.waitReady()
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
		a.quitRuntime(a.runtimeContext())
	}
}

// Each window opts into draft checks only after installing its JS listener.
// Wails dispatches event callbacks in separate goroutines, including HMR teardown.
type closeGuard struct {
	mu       sync.Mutex
	revision float64
	ready    bool
	native   bool
	sequence uint64
	pending  uint64
	deadline time.Time
	emit     func(context.Context, string, ...any)
}

func (g *closeGuard) setReady(data ...any) {
	if len(data) != 2 {
		return
	}
	ready, ok := data[0].(bool)
	revision, valid := data[1].(float64)
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok && valid && revision > g.revision {
		g.ready, g.revision = ready, revision
	}
}

// Wails decodes numeric event arguments as float64. A late response must
// never approve a different request, including after native recovery.
func (g *closeGuard) reply(a *App, data ...any) bool {
	if len(data) != 2 {
		return false
	}
	id, ok := data[0].(float64)
	state, valid := data[1].(string)
	g.mu.Lock()
	now := time.Now()
	if !ok || !valid || g.pending == 0 || id != float64(g.pending) || !now.Before(g.deadline) {
		g.mu.Unlock()
		return false
	}
	switch state {
	case "ack":
		// Bound even an acknowledged request if the webview freezes.
		g.deadline = now.Add(time.Minute)
	case "cancel":
		g.pending = 0
	case "approve":
		// Mark completion before calling Wails, which can reenter beforeClose.
		g.pending, g.native = 0, true
	default:
		g.mu.Unlock()
		return false
	}
	g.mu.Unlock()
	if state == "approve" {
		a.QuitApp()
	}
	return true
}

func (g *closeGuard) beforeClose(ctx context.Context, a *App) bool {
	if a.forceQuit.Load() {
		return false
	}
	g.mu.Lock()
	if g.native || (g.pending != 0 && time.Now().Before(g.deadline)) {
		g.mu.Unlock()
		return true
	}
	expired := g.pending
	g.native, g.pending = true, 0
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.native = false
		g.mu.Unlock()
	}()

	if expired != 0 {
		if g.emit != nil {
			g.emit(ctx, "app:close-guard-expired", expired)
		}
		const quit, cancel = "直接退出", "取消"
		answer, err := a.confirmClose(ctx, wailsRuntime.MessageDialogOptions{
			Type: wailsRuntime.QuestionDialog, Title: "草稿检查未完成",
			Message: "Hatch 未收到草稿检查结果。直接退出可能丢失未保存的修改，仍要退出吗？",
			Buttons: []string{quit, cancel}, DefaultButton: cancel, CancelButton: cancel,
		})
		return err != nil || answer != quit
	}
	if a.beforeClose(ctx) {
		return true
	}
	g.mu.Lock()
	if !g.ready || a.forceQuit.Load() {
		g.mu.Unlock()
		return false
	}
	g.sequence++
	id := g.sequence
	g.pending, g.deadline = id, time.Now().Add(3*time.Second)
	g.mu.Unlock()
	g.emit(ctx, "app:before-close-quit", id)
	return true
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
