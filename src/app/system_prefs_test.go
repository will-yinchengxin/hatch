package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/hostmonitor"
	"hatch/memo"
	"hatch/workbench/executor"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func TestPreferencesAndModuleSettings(t *testing.T) {
	a := runtimeApp(t)
	if a.GetPreferences() != (config.Preferences{DefaultTab: "scripts", CloseBehavior: "smart"}) {
		t.Fatal("unexpected first launch defaults")
	}
	p, err := a.SavePreferences(config.Preferences{OnboardingDone: true, DefaultTab: "other", CloseBehavior: "other", ShowWatermark: true})
	if err != nil || p != (config.Preferences{OnboardingDone: true, DefaultTab: "scripts", CloseBehavior: "smart", ShowWatermark: true}) ||
		p != a.GetPreferences() || p != loadTestConfig(t).Preferences {
		t.Fatal("preferences not normalized and committed", p, err)
	}
	for _, want := range []config.Modules{{AI: true}, {}} {
		epoch := a.modulesEpoch
		m, err := a.SaveModuleSettings(want)
		if err != nil || m != want.Normalized() || a.modulesEpoch != epoch+1 || a.GetConfig().Modules != m || a.GetModuleSettings() != m {
			t.Fatal("module commit", m, err)
		}
	}
	path := fsutil.AppDataPath("config.json")
	if err := os.WriteFile(path, []byte(`{"modules":{"ai":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SavePreferences(p); err != nil || a.GetConfig().Modules.AI || loadTestConfig(t).Modules.AI {
		t.Fatal("ordinary save lost manual changes", err)
	}
	before := a.GetConfig().Modules
	a.recoveryRequired = true
	if _, err := a.SaveModuleSettings(config.DefaultModules()); err == nil || loadTestConfig(t).Modules != before {
		t.Fatal("recovery barrier bypassed")
	}
	a.recoveryRequired = false
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SaveModuleSettings(config.DefaultModules()); err == nil || a.GetConfig().Modules != before {
		t.Fatal("failed save published")
	}
}

func TestConcurrentModuleAndPreferenceSaves(t *testing.T) {
	a := runtimeApp(t)
	m := config.Modules{Memo: true, Host: true}
	p := config.Preferences{DefaultTab: "memo", CloseBehavior: "hide", OnboardingDone: true}
	start := make(chan struct{})
	done := make(chan error, 2)
	go func() { <-start; _, err := a.SaveModuleSettings(m); done <- err }()
	go func() { <-start; _, err := a.SavePreferences(p); done <- err }()
	close(start)
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	for _, cfg := range []*config.Config{a.GetConfig(), loadTestConfig(t)} {
		if cfg.Preferences != p || cfg.Modules != m {
			t.Fatal("concurrent change lost")
		}
	}
	archive := workbenchArchive(t, map[string]any{"config.json": a.GetConfig()})
	if _, err := a.SavePreferences(config.Preferences{}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportBackup(archive); err != nil || a.GetPreferences() != p || loadTestConfig(t).Preferences != p {
		t.Fatal("backup did not restore preferences", err)
	}
}

func TestNativePickerOptions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "scripts")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"~": home, "~/scripts": dir, "~/missing": "", "~/file": "", "": ""} {
		opts := pickerOptions("目录", path, "", "")
		if opts.Title != "目录" || opts.DefaultDirectory != want || len(opts.Filters) != 0 {
			t.Errorf("directory options: %+v", opts)
		}
	}
	opts := pickerOptions("文件", "~/scripts", "脚本", "*.sh;*.py")
	if opts.DefaultDirectory != dir || !slices.Equal(opts.Filters, []wailsRuntime.FileFilter{{DisplayName: "脚本", Pattern: "*.sh;*.py"}}) {
		t.Fatal("file options", opts)
	}
	a := NewApp()
	if _, err := a.PickDirectory("", ""); err == nil {
		t.Fatal("directory dialog before startup")
	}
	if _, err := a.PickFile("", "", "", ""); err == nil {
		t.Fatal("file dialog before startup")
	}
}

func TestBackgroundActivity(t *testing.T) {
	a := runtimeApp(t)
	if got := a.GetBackgroundActivity(); got != (BackgroundActivity{}) || a.sched != nil {
		t.Fatal("query created activity", got)
	}
	a.hostWakeChanged(hostmonitor.CaffeinateStatus{Revision: 2, Active: true})
	a.hostWakeChanged(hostmonitor.CaffeinateStatus{Revision: 1})
	if got := a.GetBackgroundActivity(); !got.HasActive || !got.CaffeinateActive {
		t.Fatal("missed wake session", got)
	}
	a.hostWakeChanged(hostmonitor.CaffeinateStatus{Revision: 3})
	st, err := memo.New(filepath.Join(t.TempDir(), "memos.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveMemo(memo.Item{ID: "reminder", Title: "fixture", ReminderAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	a.memoReminders.Sync(st, func(memo.Item) {})
	if got := a.GetBackgroundActivity(); !got.HasActive || got.PendingReminders != 1 || got.CaffeinateActive || a.sched != nil {
		t.Fatal("reminder", got)
	}
	a.memoReminders.Stop()
	var during BackgroundActivity
	em := executor.NewEmitter(func(_ string, _ any) { during = a.GetBackgroundActivity() })
	a.runWithPreScripts("fixture", "/usr/bin/true", nil, []string{"/unauthorized"}, em)
	if !during.HasActive || during.RunningScripts != 1 || a.GetBackgroundActivity().HasActive {
		t.Fatal("script admission or early return", during)
	}
}

func TestBackgroundActivityCountsServiceOnce(t *testing.T) {
	a := runtimeApp(t)
	dir := t.TempDir()
	path, pid := filepath.Join(dir, "service.sh"), filepath.Join(dir, "service.pid")
	if err := os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	a.trackServices([]config.ScriptMeta{{Path: path, Type: config.TypeService, PidFile: pid}})
	for _, busy := range []map[string]int{nil, {path: 2}} {
		a.serviceBusy = busy
		if got := a.GetBackgroundActivity(); !got.HasActive || got.RunningScripts != 1 {
			t.Fatal("service count", got)
		}
	}
	a.serviceBusy = nil
	if err := os.Remove(pid); err != nil {
		t.Fatal(err)
	}
	if got := a.GetBackgroundActivity(); got.HasActive || got.RunningScripts != 0 {
		t.Fatal("stopped service", got)
	}
}

func TestBeforeCloseAndQuitApp(t *testing.T) {
	a := runtimeApp(t)
	ctx := context.Background()
	hidden, prompts, quits := 0, 0, 0
	if reflect.ValueOf(a.hideApp).Pointer() != reflect.ValueOf(wailsRuntime.Hide).Pointer() {
		t.Fatal("close must hide the application")
	}
	a.hideApp = func(context.Context) { hidden++ }
	a.quitRuntime = func(context.Context) {
		quits++
		if a.beforeClose(ctx) {
			t.Fatal("forced quit blocked")
		}
	}
	var answer string
	var dialogErr error
	a.confirmClose = func(_ context.Context, opts wailsRuntime.MessageDialogOptions) (string, error) {
		prompts++
		if !a.mu.TryLock() {
			t.Fatal("lock held across dialog")
		}
		a.mu.Unlock()
		if !a.beforeClose(ctx) {
			t.Fatal("allowed reentrant close")
		}
		if opts.Type != wailsRuntime.QuestionDialog || !strings.Contains(opts.Message, "定时任务 1") ||
			!slices.Equal(opts.Buttons, []string{"隐藏到后台", "仍要退出", "取消"}) || opts.DefaultButton != "隐藏到后台" || opts.CancelButton != "取消" {
			t.Fatal("unexpected dialog", opts)
		}
		return answer, dialogErr
	}
	if a.beforeClose(ctx) || a.sched != nil {
		t.Fatal("idle smart close blocked")
	}
	if err := a.ensureScheduler().Schedule("fixture", "@every 1h", func() {}); err != nil {
		t.Fatal(err)
	}
	a.cfg.Preferences.CloseBehavior = "hide"
	if !a.beforeClose(ctx) || hidden != 1 {
		t.Fatal("hide")
	}
	a.cfg.Preferences.CloseBehavior = "quit"
	if a.beforeClose(ctx) || prompts != 0 {
		t.Fatal("quit")
	}
	a.cfg.Preferences.CloseBehavior = "smart"
	for _, tc := range []struct {
		choice string
		err    error
		block  bool
	}{
		{"隐藏到后台", nil, true}, {"仍要退出", nil, false}, {"取消", nil, true}, {"", nil, true}, {"仍要退出", errors.New("failed"), true},
	} {
		answer, dialogErr = tc.choice, tc.err
		if a.beforeClose(ctx) != tc.block {
			t.Fatal("choice", answer, dialogErr)
		}
	}
	a.QuitApp()
	a.QuitApp()
	if a.beforeClose(ctx) || quits != 1 || hidden != 2 || prompts != 5 {
		t.Fatal("close counts", quits, hidden, prompts)
	}
}

func TestStartupStatusBlocksOnboarding(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status StartupStatus
	}{
		{"corrupt", StartupStatus{ConfigReadOnly: true}},
		{"recovery", StartupStatus{RecoveryRequired: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := runtimeApp(t)
			path := fsutil.AppDataPath("config.json")
			if tc.status.RecoveryRequired {
				path = recoveryMarkerPath()
			}
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
				t.Fatal(err)
			}
			a.startup(context.Background())
			if got := a.GetStartupStatus(); got != tc.status {
				t.Fatal(got)
			}
			if _, err := a.SavePreferences(config.Preferences{OnboardingDone: true}); err == nil {
				t.Fatal("blocked preferences saved")
			}
		})
	}
}

func TestNativeCloseDraftGuard(t *testing.T) {
	ctx := context.Background()
	a := runtimeApp(t)
	requests, hidden, quits := 0, 0, 0
	g := &closeGuard{emit: func(_ context.Context, name string, args ...any) {
		if name != "app:before-close-quit" || len(args) != 1 || args[0] != uint64(requests+1) {
			t.Fatalf("unexpected close event %q %v", name, args)
		}
		requests++
	}}
	a.hideApp = func(context.Context) { hidden++ }
	a.quitRuntime = func(context.Context) {
		quits++
		if g.beforeClose(ctx, a) {
			t.Fatal("frontend-approved quit recursed into the guard")
		}
	}
	for _, mode := range []string{"quit", "smart"} {
		a.cfg.Preferences.CloseBehavior = mode
		if g.beforeClose(ctx, a) || requests != 0 {
			t.Fatal("window without a listener blocked", mode)
		}
	}
	g.setReady(true, 2.0)
	g.setReady(false, 1.0) // stale teardown after HMR
	for i, mode := range []string{"quit", "smart"} {
		a.cfg.Preferences.CloseBehavior = mode
		if !g.beforeClose(ctx, a) || requests != i+1 {
			t.Fatal("missing draft check", mode, requests)
		}
		g.reply(a, float64(requests), "cancel")
	}
	a.cfg.Preferences.CloseBehavior = "hide"
	if !g.beforeClose(ctx, a) || hidden != 1 || requests != 2 {
		t.Fatal("hiding must bypass draft checks")
	}
	a.cfg.Preferences.CloseBehavior = "smart"
	a.runningScripts = 1
	var answer string
	a.confirmClose = func(context.Context, wailsRuntime.MessageDialogOptions) (string, error) { return answer, nil }
	for _, answer = range []string{"隐藏到后台", "取消", "仍要退出"} {
		if !g.beforeClose(ctx, a) {
			t.Fatal("smart close allowed without draft check", answer)
		}
		if answer != "仍要退出" && requests != 2 {
			t.Fatal("unexpected request", answer)
		}
	}
	if requests != 3 || hidden != 2 {
		t.Fatal(requests, hidden)
	}
	g.reply(a, 3.0, "cancel")
	g.setReady(false, 3.0)
	if g.beforeClose(ctx, a) || requests != 3 {
		t.Fatal("teardown left close guard active")
	}
	g.setReady(true, 4.0)
	a.QuitApp()
	a.QuitApp()
	if quits != 1 || requests != 3 || g.beforeClose(ctx, a) {
		t.Fatal("approved close must be final", quits, requests)
	}
}

func TestCloseRequestLifecycleAndRecovery(t *testing.T) {
	a := runtimeApp(t)
	ctx := context.Background()
	a.runningScripts = 1
	var id uint64
	var prompts, recovery, quits int
	g := &closeGuard{emit: func(_ context.Context, _ string, args ...any) {
		id = args[0].(uint64)
	}}
	g.setReady(true, 1.0)
	answer := "取消"
	a.confirmClose = func(_ context.Context, opts wailsRuntime.MessageDialogOptions) (string, error) {
		if !g.beforeClose(ctx, a) {
			t.Fatal("reentered native prompt")
		}
		if opts.Title == "草稿检查未完成" {
			if opts.DefaultButton != "取消" || opts.CancelButton != "取消" || !strings.Contains(opts.Message, "丢失") {
				t.Fatal("unsafe fallback", opts)
			}
			recovery++
			return answer, nil
		}
		prompts++
		return "仍要退出", nil
	}
	a.quitRuntime = func(context.Context) { quits++ }
	if !g.beforeClose(ctx, a) || id != 1 {
		t.Fatal("missing request")
	}
	g.reply(a, 1.0, "ack")
	if !g.beforeClose(ctx, a) || prompts != 1 || id != 1 || time.Until(g.deadline) < 30*time.Second {
		t.Fatal("duplicate during draft check")
	}
	g.reply(a, 1.0, "cancel")
	if !g.beforeClose(ctx, a) || id != 2 || prompts != 2 {
		t.Fatal("cancel did not release")
	}
	g.reply(a, 1.0, "approve")
	g.reply(a, 1.0, "cancel")
	if quits != 0 || !g.beforeClose(ctx, a) || id != 2 {
		t.Fatal("stale reply accepted")
	}
	g.deadline = time.Now().Add(-time.Second)
	if !g.beforeClose(ctx, a) || recovery != 1 || quits != 0 {
		t.Fatal("lost listener silently quit")
	}
	g.reply(a, 2.0, "approve")
	if !g.beforeClose(ctx, a) || id != 3 || quits != 0 {
		t.Fatal("stale approval after recovery")
	}
	g.reply(a, 3.0, "ack")
	g.deadline = time.Now().Add(-time.Second)
	answer = "直接退出"
	if g.beforeClose(ctx, a) || recovery != 2 {
		t.Fatal("frozen after ack blocked recovery")
	}
	if !g.beforeClose(ctx, a) || id != 4 {
		t.Fatal("missing final request")
	}
	g.reply(a, 4.0, "approve")
	if quits != 1 || g.beforeClose(ctx, a) {
		t.Fatal("approval must use QuitApp")
	}
}

func TestExpiredCloseReplyCannotExtendOrApprove(t *testing.T) {
	a := runtimeApp(t)
	a.quitRuntime = func(context.Context) { t.Fatal("expired approval quit") }
	expired := time.Now().Add(-time.Second)
	invalidations := 0
	g := &closeGuard{pending: 7, sequence: 7, deadline: expired, emit: func(_ context.Context, event string, data ...any) {
		if event != "app:close-guard-expired" || len(data) != 1 || data[0] != uint64(7) {
			t.Fatal("wrong close invalidation", event, data)
		}
		invalidations++
	}}
	for _, state := range []string{"ack", "approve", "cancel"} {
		if g.reply(a, 7.0, state) || g.pending != 7 || g.deadline != expired || a.forceQuit.Load() {
			t.Fatal("expired reply changed the request", state)
		}
	}
	recovered := false
	a.confirmClose = func(_ context.Context, opts wailsRuntime.MessageDialogOptions) (string, error) {
		recovered = opts.Title == "草稿检查未完成"
		return "取消", nil
	}
	if !g.beforeClose(context.Background(), a) || !recovered || g.pending != 0 || invalidations != 1 {
		t.Fatal("expired replies suppressed native recovery")
	}
}
