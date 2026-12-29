package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hatch/ai/leaderboard"
	"hatch/ai/llm"
	"hatch/ai/skills"
	"hatch/core/config"
	"hatch/hostmonitor"
	"hatch/memo"
	"hatch/workbench/executor"
	"hatch/workbench/scheduler"
	"hatch/workbench/store"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// App is the single Wails-bound object (window.go.app.App.*). The root
// package is only the binding layer: each file maps to one UI module and keeps
// methods thin — locking, persisting config and emitting events — while the
// real work lives in hatch/<module>/...
//
//	app.go / system_*.go   lifecycle, module toggles, data dir, backup
//	workbench_*.go         🗂 工作台  → hatch/workbench/*
//	ai_*.go                ✦ AI      → hatch/ai/*
//	vpn.go                 🔒 VPN    → hatch/vpn
//	memo*.go               ✓ 备忘录   → hatch/memo
type App struct {
	readyCh        chan struct{}
	startupPending bool // armed before Wails can dispatch RPCs
	startupErr     error
	cancel         context.CancelFunc
	ctx            context.Context
	forceQuit      atomic.Bool
	closing        atomic.Bool
	confirmClose   func(context.Context, wailsRuntime.MessageDialogOptions) (string, error)
	hideApp        func(context.Context)
	quitRuntime    func(context.Context)
	cfg            *config.Config
	store          *store.Store
	serviceBusy    map[string]int
	serviceEpoch   uint64
	services       map[string]*executor.ServiceManager
	mu             sync.RWMutex
	configMu       sync.Mutex // serializes config edits from snapshot through publish
	modulesEpoch   uint64     // guarded by mu
	hookOpMu       sync.Mutex // serializes hook registry edits and target writes
	mcpOpMu        sync.Mutex // serializes MCP config writes (CLI remove+add is not atomic)

	hostDiskBenchmarkLock    sync.Mutex
	hostNetworkBenchmarkLock sync.Mutex
	hostStorageAnalysisLock  sync.Mutex
	hostStorageAnalyzer      hostmonitor.StorageAnalyzer
	hostCaffeinate           hostmonitor.CaffeinateManager
	wakeRevision             uint64 // guarded by mu
	wakeActive               bool
	processReader            func() ([]hostmonitor.Process, error)
	hostAlertsCancel         context.CancelFunc

	retentionMu sync.Mutex
	backupMu    sync.Mutex // serializes backup and script cache writes

	leaderboardsOnce sync.Once
	leaderboards     *leaderboard.Service

	skillSnapshot skills.Snapshot
	tracesMu      sync.Mutex
	traceGate     chan struct{}
	traces        []llm.Trace
	traceSeq      int64
	traceBytes    int
	traceWriter   llm.TraceWriter
	tracesClosed  bool

	sched            *scheduler.Scheduler
	timerMu          sync.Mutex
	scheduleClosed   bool
	scheduleEpoch    uint64 // protected by scheduleMu
	configReadOnly   bool   // protected by mu
	recoveryRequired bool   // protected by mu
	scheduleTimer    *time.Timer
	scheduleCache    map[string]headerSchedule
	scheduleMu       sync.Mutex // serializes a complete schedule refresh
	runs             sync.WaitGroup
	runningScripts   int // guarded by mu
	runCtx           context.Context
	cancelRuns       context.CancelFunc
	shuttingDown     bool // guarded by mu

	memoStore     *memo.Store
	memoMu        sync.Mutex
	memoReminders memo.ReminderScheduler
}

// maxTraces caps the in-memory AI trace ring used when the trace dir is unavailable.
const maxTraces = 50

func NewApp() *App {
	return &App{
		readyCh:      make(chan struct{}),
		cfg:          config.Default(),
		confirmClose: wailsRuntime.MessageDialog,
		hideApp:      wailsRuntime.Hide,
		quitRuntime:  wailsRuntime.Quit,
		services:     make(map[string]*executor.ServiceManager),
	}
}

// Directly constructed Apps used by tests have no startup lifecycle.
func (a *App) waitReady() error {
	a.mu.RLock()
	pending, ch, err := a.startupPending, a.readyCh, a.startupErr
	a.mu.RUnlock()
	if pending && ch != nil {
		<-ch
		a.mu.RLock()
		err = a.startupErr
		a.mu.RUnlock()
	}
	return err
}

func (a *App) finishStartupLocked(err error) {
	if a.startupPending {
		a.startupPending, a.startupErr = false, err
		close(a.readyCh)
	}
}

func (a *App) startup(ctx context.Context) {
	a.startupWithLoader(ctx, config.Load)
}

func (a *App) startupWithLoader(parent context.Context, load func() (*config.Config, error)) {
	ctx, cancel := context.WithCancel(parent)
	a.mu.Lock()
	if a.ctx != nil || a.shuttingDown {
		a.mu.Unlock()
		cancel()
		return
	}
	a.ctx, a.cancel = ctx, cancel
	a.startupPending = true
	if a.readyCh == nil {
		a.readyCh = make(chan struct{})
	}
	a.mu.Unlock()
	stop := context.AfterFunc(ctx, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.finishStartupLocked(ctx.Err())
	})
	defer stop()

	// Presence alone is sufficient. A damaged or unreadable marker must
	// never reactivate jobs left behind by an incomplete rollback.
	_, markerErr := os.Lstat(recoveryMarkerPath())
	recovery := !os.IsNotExist(markerErr)
	cfg, err := load()
	if ctx.Err() != nil {
		a.mu.Lock()
		a.finishStartupLocked(ctx.Err())
		a.mu.Unlock()
		return
	}
	readOnly := err != nil
	if err != nil {
		slog.Error("config read-only", "error", err)
	}

	st, err := store.New()
	if err != nil {
		st, _ = store.NewWithPath("/tmp/hatch-scripts.json")
	}

	ms, err := memo.New(memo.DefaultStorePath())
	if err != nil {
		slog.Error("memo store read-only", "error", err)
	}
	if recovery {
		slog.Error("backup recovery required", "marker", recoveryMarkerPath())
		// Freeze the store before a newly released RPC can write to it.
		a.memoReminders.SuspendForRecovery(ms)
	}
	services := make(map[string]*executor.ServiceManager)
	if !recovery && st != nil {
		for _, script := range st.All() {
			if script.Type == config.TypeService {
				services[script.Path] = a.newServiceManager(script)
			}
		}
	}
	if !recovery && !readOnly && needsProviderMigration(cfg) {
		cfg = migrateStartupProvider(ctx, cfg)
	}
	a.memoMu.Lock()
	a.mu.Lock()
	if !a.startupPending || ctx.Err() != nil {
		a.finishStartupLocked(ctx.Err())
		a.mu.Unlock()
		a.memoMu.Unlock()
		return
	}
	a.cfg, a.store, a.memoStore = cfg, st, ms
	a.services = services
	a.configReadOnly, a.recoveryRequired = readOnly, recovery
	if !recovery {
		a.syncHostAlertsLocked()
	}
	a.finishStartupLocked(nil)
	a.mu.Unlock()
	a.memoMu.Unlock()

	a.startBackground(ctx, recovery)
}

func (a *App) startBackground(ctx context.Context, recovery bool) {
	if !recovery {
		go func() {
			for _, sm := range a.serviceSnapshot() {
				if ctx.Err() != nil {
					return
				}
				sm.Status()
			}
		}()
		a.ScheduleMemoReminders()
	}

	// Retention (AI traces, run history, memo files) on startup, then hourly.
	go func() {
		a.ApplyRetention()
		t := time.NewTicker(1 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.ApplyRetention()
			}
		}
	}()

	if recovery {
		return
	}
	go func() {
		// run after a short delay so ScanAll has populated the store on first launch
		timer := time.NewTimer(500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
			a.ApplyAllSchedules()
		}
	}()
}

func (a *App) runtimeContext() context.Context {
	a.waitReady()
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.ctx
}

func (a *App) shutdown(_ context.Context) {
	a.hostStorageAnalyzer.CancelScan()
	a.mu.Lock()
	a.shuttingDown = true
	a.finishStartupLocked(context.Canceled)
	cancel := a.cancel
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.scheduleMu.Lock()
	a.mu.Lock()
	a.cancelSchedules(true)
	if a.cancelRuns != nil {
		a.cancelRuns()
	}
	if a.sched != nil {
		a.sched.Stop()
	}
	a.mu.Unlock()
	a.scheduleMu.Unlock()
	a.runs.Wait()
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer flushCancel()
	a.tracesMu.Lock()
	a.tracesClosed = true
	a.tracesMu.Unlock()
	if err := a.traceWriter.Close(flushCtx); err != nil {
		slog.Warn("trace shutdown", "error", err, "unwritten", a.traceWriter.Pending())
	}
	a.hostCaffeinate.Shutdown()

	a.memoReminders.Stop()
}

func migrateStartupProvider(ctx context.Context, cfg *config.Config) *config.Config {
	next := cfg.Clone()
	addLegacyProvider(next)
	if ctx.Err() == nil && next.Save() == nil {
		return next
	}
	return cfg
}

func needsProviderMigration(cfg *config.Config) bool {
	return len(cfg.AIProviders) == 0 && cfg.AI.BaseURL != ""
}

func addLegacyProvider(cfg *config.Config) error {
	if needsProviderMigration(cfg) {
		id := fmt.Sprintf("p-%d", time.Now().UnixNano())
		cfg.AIProviders = []config.AIProvider{{
			ID: id, Name: "默认", BaseURL: cfg.AI.BaseURL, APIKey: cfg.AI.APIKey, Model: cfg.AI.Model,
		}}
		cfg.ActiveProviderID = id
	}
	return nil
}

func (a *App) migrateAIProviders() {
	if err := a.waitConfigReady(); err != nil {
		return
	}
	if needsProviderMigration(a.GetConfig()) {
		_ = a.updateConfig(addLegacyProvider)
	}
}

// activeAIConfig returns the AIConfig for the currently active provider.
// Caller must hold a.mu.
func (a *App) activeAIConfig() config.AIConfig {
	if a.cfg.ActiveProviderID != "" {
		for _, p := range a.cfg.AIProviders {
			if p.ID == a.cfg.ActiveProviderID {
				return config.AIConfig{
					Enabled:         a.cfg.AI.Enabled,
					BaseURL:         p.BaseURL,
					APIKey:          p.APIKey,
					Model:           p.Model,
					TraceRetainDays: a.cfg.AI.TraceRetainDays,
				}
			}
		}
	}
	return a.cfg.AI
}

// readyAI returns the active provider config, or an error explaining what is
// missing. Suggest* methods call it before doing any work.
func (a *App) readyAI() (config.AIConfig, error) {
	if err := a.waitReady(); err != nil {
		return config.AIConfig{}, err
	}
	a.mu.RLock()
	ai := a.activeAIConfig()
	a.mu.RUnlock()
	return ai, llm.Validate(ai)
}

// callAIOp runs one AI op: it applies the user's prompt override for op (if
// any), calls the model, and records the trace (memory + JSONL + ai:trace event).
func (a *App) callAIOp(op string, ai config.AIConfig, systemPrompt, userPrompt string) (string, error) {
	return a.callAIOpContext(a.runtimeContext(), op, ai, systemPrompt, userPrompt)
}

func (a *App) callAIOpContext(ctx context.Context, op string, ai config.AIConfig, systemPrompt, userPrompt string) (string, error) {
	if err := llm.Validate(ai); err != nil {
		return "", err
	}
	content, trace, err := llm.Chat(ctx, op, ai, a.effectivePrompt(op, systemPrompt), userPrompt)
	if trace.At != "" { // the request was actually sent
		a.recordTrace(trace)
	}
	return content, err
}

// effectivePrompt returns the user override (if any) for an op, else the built-in default.
func (a *App) effectivePrompt(op, defaultPrompt string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if v, ok := a.cfg.PromptTemplates[op]; ok && strings.TrimSpace(v) != "" {
		return v
	}
	return defaultPrompt
}

func (a *App) emit(event string, payload any) {
	if ctx := a.runtimeContext(); ctx != nil {
		wailsRuntime.EventsEmit(ctx, event, payload)
	}
}
