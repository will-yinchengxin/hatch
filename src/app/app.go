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
	cancel       context.CancelFunc
	ctx          context.Context
	forceQuit    atomic.Bool
	closing      atomic.Bool
	confirmClose func(context.Context, wailsRuntime.MessageDialogOptions) (string, error)
	hideApp      func(context.Context)
	quitRuntime  func(context.Context)
	cfg          *config.Config
	store        *store.Store
	serviceBusy  map[string]int
	serviceEpoch uint64
	services     map[string]*executor.ServiceManager
	mu           sync.RWMutex
	configMu     sync.Mutex // serializes config edits from snapshot through publish
	modulesEpoch uint64     // guarded by mu
	hookOpMu     sync.Mutex // serializes hook registry edits and target writes
	mcpOpMu      sync.Mutex // serializes MCP config writes (CLI remove+add is not atomic)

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
		confirmClose: wailsRuntime.MessageDialog,
		hideApp:      wailsRuntime.Hide,
		quitRuntime:  wailsRuntime.Quit,
		services:     make(map[string]*executor.ServiceManager),
	}
}

func (a *App) startup(ctx context.Context) {
	ctx, a.cancel = context.WithCancel(ctx)
	a.ctx = ctx

	// Presence alone is sufficient. A damaged or unreadable marker must
	// never reactivate jobs left behind by an incomplete rollback.
	_, markerErr := os.Lstat(recoveryMarkerPath())
	a.recoveryRequired = !os.IsNotExist(markerErr)
	cfg, err := config.Load()
	a.configReadOnly = err != nil
	if err != nil {
		slog.Error("config read-only", "error", err)
	}
	a.cfg = cfg

	st, err := store.New()
	if err != nil {
		st, _ = store.NewWithPath("/tmp/hatch-scripts.json")
	}
	a.store = st

	ms, err := memo.New(memo.DefaultStorePath())
	if err != nil {
		slog.Error("memo store read-only", "error", err)
	}
	a.memoStore = ms

	if a.recoveryRequired {
		slog.Error("backup recovery required", "marker", recoveryMarkerPath())
		a.memoReminders.SuspendForRecovery(ms)
	} else {
		a.syncHostAlertsLocked()
		a.restoreServices()
		a.migrateAIProviders()
		a.ScheduleMemoReminders()
	}

	// Retention (AI traces, run history, memo files) on startup, then hourly.
	go a.ApplyRetention()
	go func() {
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

	if a.recoveryRequired {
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

func (a *App) shutdown(_ context.Context) {
	a.hostStorageAnalyzer.CancelScan()
	if a.cancel != nil {
		a.cancel()
	}
	a.scheduleMu.Lock()
	a.mu.Lock()
	a.shuttingDown = true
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

// restoreServices rebuilds ServiceManager instances for service-type scripts.
func (a *App) restoreServices() {
	if a.store == nil {
		return
	}
	for _, s := range a.store.All() {
		if s.Type == config.TypeService {
			sm := a.newServiceManager(s)
			a.mu.Lock()
			a.services[s.Path] = sm
			a.mu.Unlock()
			sm.Status()
		}
	}
}

// ─── AI plumbing shared by every module ──────────────────────────────────────

// migrateAIProviders creates a provider entry from the legacy AI config if none exist yet.
func (a *App) migrateAIProviders() {
	if len(a.cfg.AIProviders) != 0 || a.cfg.AI.BaseURL == "" {
		return
	}
	_ = a.updateConfig(func(cfg *config.Config) error {
		id := fmt.Sprintf("p-%d", time.Now().UnixNano())
		cfg.AIProviders = []config.AIProvider{{
			ID: id, Name: "默认", BaseURL: cfg.AI.BaseURL, APIKey: cfg.AI.APIKey, Model: cfg.AI.Model,
		}}
		cfg.ActiveProviderID = id
		return nil
	})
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
	a.mu.RLock()
	ai := a.activeAIConfig()
	a.mu.RUnlock()
	return ai, llm.Validate(ai)
}

// callAIOp runs one AI op: it applies the user's prompt override for op (if
// any), calls the model, and records the trace (memory + JSONL + ai:trace event).
func (a *App) callAIOp(op string, ai config.AIConfig, systemPrompt, userPrompt string) (string, error) {
	return a.callAIOpContext(a.ctx, op, ai, systemPrompt, userPrompt)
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
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, event, payload)
	}
}
