package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hatch/ai/llm"
	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/core/macos"
	"hatch/memo"
	"hatch/workbench/executor"
)

func TestCoreRPCsWaitForPublication(t *testing.T) {
	a := runtimeApp(t)
	a.startupPending = true // Run arms this before even registering the RPCs.
	st, err := memo.New(memo.DefaultStorePath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveMemo(memo.Item{ID: "core"}); err != nil {
		t.Fatal(err)
	}
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		a.startupWithLoader(context.Background(), func() (*config.Config, error) {
			close(entered)
			<-release
			cfg := config.Default()
			cfg.Preferences.DefaultTab = "memo"
			return cfg, nil
		})
	}()
	<-entered
	var wg sync.WaitGroup
	early := make(chan struct{}, 1)
	for range 8 {
		for _, rpc := range []func(){
			func() {
				if a.GetStartupStatus() != (StartupStatus{}) {
					t.Error("unexpected startup flags")
				}
			},
			func() {
				if !a.GetModuleSettings().Memo {
					t.Error("missing modules")
				}
			},
			func() {
				if a.GetPreferences().DefaultTab != "memo" {
					t.Error("stale preferences")
				}
			},
			func() {
				if a.GetConfig().Preferences.DefaultTab != "memo" {
					t.Error("stale config")
				}
			},
			func() {
				items, err := a.ListMemos()
				if err != nil || len(items) != 1 || items[0].ID != "core" {
					t.Error(items, err)
				}
			},
		} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rpc()
				select {
				case early <- struct{}{}:
				default:
				}
			}()
		}
	}
	select {
	case <-early:
		t.Error("RPC returned before publication")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	done := make(chan struct{})
	go func() { wg.Wait(); <-finished; close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("startup deadlock")
	}
}

func TestCoreWaitCancellationAndDirectApp(t *testing.T) {
	for _, a := range []*App{{}, NewApp()} {
		if a.GetConfig() == nil || a.GetPreferences().DefaultTab == "" {
			t.Fatal("unusable standalone app")
		}
	}
	a := runtimeApp(t)
	path := fsutil.AppDataPath("config.json")
	const original = "{ \"preferences\": { \"defaultTab\": \"memo\" } }\n"
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		a.startupWithLoader(ctx, func() (*config.Config, error) { close(entered); <-release; return config.Default(), nil })
	}()
	<-entered
	done := make(chan error, 1)
	go func() { _, err := a.ListMemos(); done <- err }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Error("cancellation did not unblock RPC")
	}
	defer func() { close(release); <-finished }()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(3)
		go func() { defer wg.Done(); a.GetClaudeCodePresets() }()
		go func() { defer wg.Done(); a.GetCodexPresets() }()
		go func() {
			defer wg.Done()
			if _, err := a.GetAntigravityPresets(); !errors.Is(err, context.Canceled) {
				t.Errorf("cancelled seed: %v", err)
			}
		}()
	}
	wg.Wait()
	if err := a.updateMCPMeta("test", func(*config.MCPMeta) { t.Fatal("MCP edit after cancel") }, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != original {
		t.Fatal("cancelled RPC changed config", err)
	}
}

func TestCommitConfigLifecycleBarrier(t *testing.T) {
	a := runtimeApp(t)
	a.configMu.Lock()
	defer a.configMu.Unlock()
	for _, state := range []string{"pending", "failed", "shutdown"} {
		a.startupPending, a.shuttingDown = state == "pending", state == "shutdown"
		a.startupErr = nil
		if state == "failed" {
			a.startupErr = errors.New("startup failed")
		}
		if err := a.commitConfig(config.Default()); err == nil {
			t.Fatal("allowed config commit", state)
		}
	}
	if _, err := os.Stat(fsutil.AppDataPath("config.json")); !os.IsNotExist(err) {
		t.Fatal("wrote config", err)
	}
}

func TestMemoDirectoryNormalized(t *testing.T) {
	a := runtimeApp(t)
	dir := t.TempDir()
	if err := a.SaveMemoSettings(dir+"/", 10, false); err != nil {
		t.Fatal(err)
	}
	if loadTestConfig(t).Memo.FilesDir != dir || resolvedMemoFilesDir(dir+"/") != dir {
		t.Fatal("managed directory must be clean on disk and when loading old settings")
	}
}

func TestTraceLiveSummaryAndEvictedDetail(t *testing.T) {
	a := runtimeApp(t)
	input := llm.Trace{Op: "test", At: "12:00", Model: "fixture", SystemPrompt: "private", UserPrompt: "private", RawResponse: strings.Repeat("body", 128<<10), Error: "private"}
	var live llm.TraceSummary
	a.recordTraceWithEmitter(input, func(event string, payload any) {
		if event != "ai:trace" {
			t.Fatal(event)
		}
		live = payload.(llm.TraceSummary)
		raw, err := json.Marshal(payload)
		if err != nil || len(raw) > 256 || !live.Failed || strings.Contains(string(raw), "private") {
			t.Fatal("large or sensitive summary")
		}
	})
	// Force a cache-only read by making the configured directory unusable.
	dir := a.cfg.TraceLogDir
	a.cfg.TraceLogDir = "/"
	got, err := a.GetAITraceDetail(live.ID)
	if err != nil || got.RawResponse != input.RawResponse {
		t.Fatal("immediate cache miss", err)
	}
	a.cfg.TraceLogDir = dir
	for range maxTraces {
		a.recordTrace(llm.Trace{Op: "later"})
	}
	got, err = a.GetAITraceDetail(live.ID)
	if err != nil || got.RawResponse != input.RawResponse {
		t.Fatal("disk fallback", err)
	}
	if err := a.clearTraces(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.GetAITraceDetail(live.ID); err == nil {
		t.Fatal("cleared trace resurfaced")
	}
}

func TestOverlapIDsAndOrphanRunRelease(t *testing.T) {
	a := runtimeApp(t)
	path := filepath.Join(t.TempDir(), "orphan.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n/bin/sleep 5 &\nprintf 'held'\n: > \"$0.ready\"\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	manual, scheduled := nextRunID("manual", path), nextRunID("sched", path)
	if manual == scheduled || scheduled == nextRunID("sched", path) || !strings.HasSuffix(scheduled, ":"+path) {
		t.Fatal("nonunique run IDs")
	}
	var done bool
	a.runWithPreScripts(manual, path, nil, nil, executor.NewBatchedEmitter(path, func(name string, event any) {
		if name == executor.EventDone {
			e := event.(executor.DoneEvent)
			done = e.ID == manual && e.ExitCode == 0 && e.ScriptPath == path
		}
	}))
	// WaitDelay starts at leader exit. Exclude zsh login and the OS
	// launch check for a freshly created executable from the pipe budget.
	marker, err := os.Stat(path + ".ready")
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(marker.ModTime())
	if !done || elapsed < 900*time.Millisecond || elapsed > 2*time.Second || a.GetBackgroundActivity().RunningScripts != 0 {
		t.Fatal(done, elapsed)
	}
	rows := a.ListRecentRunsSorted(1)
	if len(rows) != 1 || rows[0].StdoutTail != "" || rows[0].Script != path {
		t.Fatal(rows)
	}
	chunk, err := a.GetRunLogChunk(path, rows[0].ID, 0, 4096)
	if err != nil || !strings.HasSuffix(chunk.Content, "[out] held\n") {
		t.Fatal(chunk, err)
	}
	t.Log("inherited pipe released after", elapsed)
}

func TestOrdinaryScanPreservesCLICache(t *testing.T) {
	a := runtimeApp(t)
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	const name = "hatch-scan-cache-test"
	if macos.FindCLI(name) != "" {
		t.Fatal("fixture already installed")
	}
	tool := filepath.Join(dir, name)
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ScanAll(); err != nil {
		t.Fatal(err)
	}
	if macos.FindCLI(name) != "" {
		t.Fatal("ordinary scan cleared negative cache")
	}
	macos.InvalidateCLICache()
	if macos.FindCLI(name) != tool {
		t.Fatal("explicit refresh missed new CLI")
	}
}

func TestCanceledStartupProviderMigration(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	path := fsutil.AppDataPath("config.json")
	if !fsutil.IsPathInside(path, home) {
		t.Fatal("expected isolated config")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const original = "{ \"ai\": { \"baseUrl\": \"https://fixture.invalid\" } }\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load()
	if err != nil || !needsProviderMigration(cfg) {
		t.Fatal("expected legacy config", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := migrateStartupProvider(ctx, cfg); got != cfg || !needsProviderMigration(cfg) {
		t.Fatal("cancelled migration published")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != original {
		t.Fatal("cancelled migration changed config", err)
	}
	if got := migrateStartupProvider(context.Background(), cfg); len(got.AIProviders) != 1 || len(loadTestConfig(t).AIProviders) != 1 {
		t.Fatal("live startup should migrate")
	}
}
