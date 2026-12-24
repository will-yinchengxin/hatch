package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"hatch/ai/hooks"
	"hatch/ai/llm"
	"hatch/ai/mcp"
	"hatch/core/autostart"
	"hatch/core/backup"
	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/core/macos"
	"hatch/hostmonitor"
	"hatch/memo"
	"hatch/workbench/executor"
	"hatch/workbench/store"
)

func TestGetConfigDetachedSnapshot(t *testing.T) {
	a := NewApp()
	a.cfg = config.Default()
	a.cfg.OverrideMeta["script"] = config.ScriptMeta{
		Env:  map[string]string{"a": "original"},
		Args: []config.ArgDef{},
	}
	a.cfg.ScriptOrders = map[string][]string{"dir": {"script"}}
	a.cfg.MCPMeta = []config.MCPMeta{{Parked: map[string]string{"test": "original"}}}

	snapshot := a.GetConfig()
	snapshot.ScriptOrders["dir"][0] = "edited"
	snapshot.OverrideMeta["script"].Env["a"] = "edited"
	snapshot.MCPMeta[0].Parked["test"] = "edited"
	if a.cfg.ScriptOrders["dir"][0] != "script" || a.cfg.OverrideMeta["script"].Env["a"] != "original" || a.cfg.MCPMeta[0].Parked["test"] != "original" {
		t.Fatal("snapshot mutated live configuration")
	}
	if snapshot.OverrideMeta["script"].Args == nil {
		t.Fatal("explicit empty arguments changed into nil")
	}
}

func TestScheduleCanClearHeaderAndReset(t *testing.T) {
	a := NewApp()
	t.Setenv("HOME", t.TempDir())
	a.cfg = config.Default()
	var err error
	a.store, err = store.NewWithPath(filepath.Join(t.TempDir(), "scripts.json"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "script.sh")
	a.cfg.Directories = []config.Directory{{Path: filepath.Dir(path), IsScriptDir: true}}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n# @hatch.schedule: @every 1h\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	meta := config.ScriptMeta{Path: path, Schedule: "@every 1h"}
	if err := a.store.UpdateMeta(meta); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.RemoveSchedule(meta.Path) })

	a.ApplyAllSchedules()
	if len(a.ListSchedules()) != 1 {
		t.Fatal("header schedule should run")
	}
	if err := a.SetScriptFavorite(meta.Path, true); err != nil {
		t.Fatal(err)
	}
	a.ApplyAllSchedules()
	if len(a.ListSchedules()) != 1 {
		t.Fatal("favorite must preserve header schedule")
	}
	meta.Schedule = ""
	if err := a.SaveScriptMeta(meta); err != nil {
		t.Fatal(err)
	}
	a.ApplyAllSchedules()
	if len(a.ListSchedules()) != 0 {
		t.Fatal("explicit empty schedule must disable the job")
	}
	if err := a.DeleteScriptMeta(meta.Path); err != nil {
		t.Fatal(err)
	}
	a.ApplyAllSchedules()
	if len(a.ListSchedules()) != 1 {
		t.Fatal("reset must restore the header schedule")
	}
}

func TestPreScriptLogsUseParentRunAndFailureStopsChain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := NewApp()
	a.cfg = config.Default()
	dir := t.TempDir()
	a.cfg.Directories = []config.Directory{{Path: dir, IsScriptDir: true}}
	pre := filepath.Join(dir, "pre.sh")
	main := filepath.Join(dir, "main.sh")
	if err := os.WriteFile(pre, []byte("#!/bin/sh\necho before\necho pre-error >&2\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, []byte("#!/bin/sh\necho should-not-run\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	logs := make(map[string]string)
	var done []executor.DoneEvent
	var statuses []string
	firstEvent := ""
	emitter := executor.NewEmitter(func(event string, payload any) {
		mu.Lock()
		defer mu.Unlock()
		if firstEvent == "" {
			firstEvent = event
		}
		switch e := payload.(type) {
		case executor.StatusEvent:
			if e.ID != "parent" {
				t.Errorf("unexpected status ID %s", e.ID)
			}
			statuses = append(statuses, e.Status)
		case executor.LogEvent:
			if e.ID != "parent" {
				t.Errorf("unexpected log ID %s", e.ID)
			}
			logs[e.Line] = e.Stream
		case executor.DoneEvent:
			done = append(done, e)
		}
	})
	a.runWithPreScripts("parent", main, nil, []string{pre}, emitter)
	if firstEvent != executor.EventStatus || !slices.Equal(statuses, []string{"running", "error"}) {
		t.Fatalf("unexpected start/statuses: %s, %v", firstEvent, statuses)
	}
	if logs["before"] != "stdout" || logs["pre-error"] != "stderr" || logs["should-not-run"] != "" {
		t.Fatalf("unexpected output: %v", logs)
	}
	if len(done) != 1 || done[0].ExitCode != 99 || done[0].ID != "parent" {
		t.Fatalf("unexpected completions: %+v", done)
	}
}

func TestImportBackupReloadsActiveDataAndShutdownStopsTimers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	a := NewApp()
	t.Cleanup(func() { a.shutdown(context.Background()) })

	a.cfg = config.Default()
	a.cfg.Directories = []config.Directory{{Path: home, IsScriptDir: true}}
	a.cfg.Memo.FilesDir = filepath.Join(home, "original-attachments")
	if err := a.cfg.Save(); err != nil {
		t.Fatal(err)
	}
	st, err := a.ensureMemoStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(a.cfg.Memo.FilesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(a.cfg.Memo.FilesDir, "2026-03", "saved-file")
	if err := os.MkdirAll(filepath.Dir(original), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(original, []byte("backup contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	item := memo.Item{ID: "saved-memo", Title: "Saved memo", Status: "todo",
		ReminderAt:  time.Now().Add(time.Hour).Unix(),
		Attachments: []memo.Attachment{{ID: "saved-file", ManagedPath: original, Kind: "file"}},
	}
	if _, err := st.SaveMemo(item); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveVocab(memo.VocabEntry{ID: "saved-word", Word: "hatch"}); err != nil {
		t.Fatal(err)
	}
	a.store, err = store.New()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(home, "s.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n# @hatch.schedule: @every 1h\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Replace([]config.ScriptMeta{{Path: script, Type: config.TypeService}}); err != nil {
		t.Fatal(err)
	}
	result, err := a.ExportBackup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(home, "restored-attachments")
	a.cfg.Memo.FilesDir = dest
	if err := a.cfg.Save(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.DeleteMemo(item.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Replace(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportBackup(result.Path); err != nil {
		t.Fatal(err)
	}
	restored, ok := st.Memo(item.ID)
	if !ok || len(st.AllVocab()) != 1 || restored.Attachments[0].ManagedPath != filepath.Join(dest, "2026-03", "saved-file") {
		t.Fatalf("memo store wasn't restored: %+v", restored)
	}
	if b, err := os.ReadFile(restored.Attachments[0].ManagedPath); err != nil || string(b) != "backup contents" {
		t.Fatal("restored attachment unreachable", err)
	}
	if len(a.ListSchedules()) != 0 || a.services[script] == nil || a.memoReminders.Pending() != 1 {
		t.Fatal("restored runtime state is incomplete")
	}
	a.shutdown(context.Background())
	a.ApplyAllSchedules()
	a.ScheduleMemoReminders()
	if len(a.ListSchedules()) != 0 || a.memoReminders.Pending() != 0 {
		t.Fatal("shutdown allowed pending schedules or reminders")
	}
}

func TestConcurrentRetentionAndMemoUpdates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := NewApp()
	a.cfg = config.Default()
	a.cfg.Memo.FilesDir = home
	st, err := a.ensureMemoStore()
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(home, "old")
	if err := os.WriteFile(old, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveMemo(memo.Item{ID: "m", Title: "keep", Attachments: []memo.Attachment{{ManagedPath: old}}}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st.AllMemos()
			a.ApplyRetention()
			if _, err := st.CleanupAttachmentsChecked(home, 1); err != nil {
				t.Error(err)
			}
			if _, err := a.MarkMemoDone("m", true); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	item, _ := st.Memo("m")
	if item.Title != "keep" || item.Status != "done" || item.Attachments[0].CleanedAt == 0 {
		t.Fatal(item)
	}
	if err := a.DeleteMemo("m"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.MarkMemoDone("m", true); err == nil || len(st.AllMemos()) != 0 {
		t.Fatal("resurrected")
	}
}

func TestZshrcSnapshotAndOversize(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := NewApp()
	a.cfg = config.Default()
	path := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(path, []byte("export X=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				if err := a.SaveZshrcAnnotation("export:X", "test"); err != nil {
					t.Error(err)
				}
				if _, err := a.ParseZshrc(); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	raw := strings.Repeat("x", 24000) + "尾"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SuggestZshrcOrganization(""); err == nil || !strings.Contains(err.Error(), "24000") {
		t.Fatal("AI would see truncated content")
	}
	if _, err := a.ApplyZshrcOrganization("short"); err == nil {
		t.Fatal("unsafe replacement")
	}
	if b, _ := os.ReadFile(path); string(b) != raw {
		t.Fatal("tail lost")
	}
}

func TestShutdownCancelsRunGroup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := NewApp()
	a.cfg = config.Default()
	marker := filepath.Join(home, "pid")
	a.RunScript("run", "/bin/sh", []string{"-c", "trap '' TERM; echo $$ > \"$1\"; /bin/sleep 30 & wait", "sh", marker})
	defer a.shutdown(context.Background())
	until := time.Now().Add(5 * time.Second)
	var pid int
	for pid <= 1 {
		b, _ := os.ReadFile(marker)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		if time.Now().After(until) {
			t.Fatal("not running")
		}
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	a.shutdown(context.Background())
	for macos.ProcessGroupAlive(pid) && time.Since(start) < 3*time.Second {
		time.Sleep(10 * time.Millisecond)
	}
	if macos.ProcessGroupAlive(pid) || time.Since(start) > 4*time.Second {
		t.Fatal("oneshot group survived shutdown")
	}
	if runs, _ := a.ListRuns("/bin/sh"); len(runs) != 1 {
		t.Fatal("shutdown did not drain archive")
	}
}

func TestTrashOutsideAppLock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a := NewApp()
	a.cfg = config.Default()
	a.cfg.Directories = []config.Directory{{IsScriptDir: true, Path: home}}
	path := filepath.Join(home, "example.sh")
	a.cfg.OverrideMeta[path] = config.ScriptMeta{Path: path}
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	moved, err := a.trashScriptFile(path, func(path string) (string, error) {
		if !a.mu.TryLock() {
			t.Fatal("move blocked the application")
		}
		a.mu.Unlock()
		return macos.MoveToTrash(path)
	})
	if err != nil || filepath.Dir(moved) != filepath.Join(home, ".Trash") {
		t.Fatal(moved, err)
	}
	if _, ok := a.GetConfig().OverrideMeta[path]; ok {
		t.Fatal("metadata survived trash")
	}
	a.shutdown(context.Background())
}

func TestImportValidatesBeforeCommitLocks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := NewApp()
	a.cfg = config.Default()
	path := filepath.Join(t.TempDir(), "bad.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	out, err := zw.Create("memos.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := out.Write([]byte("{\"memos\":false}")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := a.ImportBackup(path); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "memos.json") {
			t.Fatal("malformed backup accepted", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("archive validation waited on commit lock")
	}
	if _, err := os.Stat(memo.DefaultStorePath()); !os.IsNotExist(err) {
		t.Fatal("wrote invalid store")
	}
}

func TestReminderConditionalUpdate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := NewApp()
	a.cfg = config.Default()
	st, err := a.ensureMemoStore()
	if err != nil {
		t.Fatal(err)
	}
	item := memo.Item{ID: "m", ReminderAt: 123, ReminderMode: "silent", Title: "keep"}
	if _, err := st.SaveMemo(item); err != nil {
		t.Fatal(err)
	}
	fire := func(at int64) {
		a.fireMemoReminder(st, memo.Item{ID: item.ID, ReminderAt: at})
	}
	fire(100)
	if m, _ := st.Memo(item.ID); m.ReminderSentAt != 0 {
		t.Fatal("obsolete alarm fired")
	}
	fire(123)
	if m, _ := st.Memo(item.ID); m.ReminderSentAt == 0 || m.Title != "keep" {
		t.Fatal("missing reminder", m)
	}
	if err := a.DeleteMemo(item.ID); err != nil {
		t.Fatal(err)
	}
	fire(123)
	if len(st.AllMemos()) != 0 {
		t.Fatal("stale timer resurrected memo")
	}
}

func runtimeApp(t *testing.T) *App {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	a := NewApp()
	a.cfg = config.Default()
	a.cfg.TraceLogDir = t.TempDir()
	a.cfg.Memo.FilesDir = t.TempDir()
	var err error
	a.store, err = store.NewWithPath(filepath.Join(home, "cache.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.shutdown(context.Background()) })
	return a
}

func TestTraceBindingsClearAndShutdown(t *testing.T) {
	a := runtimeApp(t)
	for i := 0; i < 24; i++ {
		a.recordTrace(llm.Trace{Op: strconv.Itoa(i), RawResponse: strings.Repeat("x", 200000)})
	}
	if a.traceBytes > 4<<20 || len(a.traces) >= 24 {
		t.Fatal("payload budget")
	}
	a.ClearAITraces()
	if len(a.GetAITraces()) != 0 || a.GetAITraceStorageInfo().TotalTraces != 0 {
		t.Fatal("resurrected trace")
	}
	for _, op := range []string{"a", "b", "c"} {
		a.recordTrace(llm.Trace{Op: op, RawResponse: "body-" + op})
	}
	first, err := a.GetAITraceSummaries(2, "")
	if err != nil || first.TotalCount != 3 || !first.HasMore || first.NextCursor == "" || len(first.Items) != 2 || first.Items[0].Op != "c" {
		t.Fatal(first, err)
	}
	next, err := a.GetAITraceSummaries(2, first.NextCursor)
	if err != nil || next.HasMore || len(next.Items) != 1 || next.Items[0].Op != "a" {
		t.Fatal(next, err)
	}
	detail, err := a.GetAITraceDetail(first.Items[1].ID)
	if err != nil || detail.RawResponse != "body-b" {
		t.Fatal(detail, err)
	}
	if _, err = a.GetAITraceDetail("../bad"); err == nil {
		t.Fatal("unsafe id")
	}
	if _, err = a.GetAITraceSummaries(2, "stale"); err == nil {
		t.Fatal("stale cursor")
	}
	a.recordTrace(llm.Trace{Op: "last"})
	a.shutdown(context.Background())
	if traces := llm.ReadTraces(a.cfg.TraceLogDir, 3); len(traces) != 4 || traces[0].Op != "last" {
		t.Fatal("missing shutdown flush")
	}
}

func TestRunLogChunkBinding(t *testing.T) {
	a := runtimeApp(t)
	dir := filepath.Join(executor.HistoryRoot(), "task")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := strings.Repeat("中文!", 100000)
	if err := os.WriteFile(filepath.Join(dir, "run.log"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for {
		off := int64(got.Len())
		c, err := a.GetRunLogChunk("/tmp/task", "run", off, 1<<20)
		if err != nil || !utf8.ValidString(c.Content) || len(c.Content) > 256<<10 || c.TotalSize != int64(len(data)) || c.NextOffset != off+int64(len(c.Content)) || c.NextOffset <= off {
			t.Fatal(c.NextOffset, err)
		}
		got.WriteString(c.Content)
		if c.EOF {
			break
		}
	}
	if data != got.String() {
		t.Fatal("lost bytes")
	}
	if _, err := a.GetRunLogChunk("task", "../unsafe", 0, 10); err == nil {
		t.Fatal("invalid id")
	}
	if _, err := a.GetRunLogChunk("task", "run", -1, 10); err == nil {
		t.Fatal("invalid offset")
	}
}

func TestThumbnailBinding(t *testing.T) {
	a := runtimeApp(t)
	att := memo.Attachment{Kind: "image", ManagedPath: filepath.Join(a.memoFilesDir(), "test.png")}
	f, err := os.Create(att.ManagedPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = png.Encode(f, image.NewGray(image.Rect(0, 0, 1600, 800))); err != nil {
		t.Fatal(err)
	}
	f.Close()
	for dim, want := range map[int]int{0: 320, 120: 120, 9999: 1024} {
		url, err := a.GetMemoAttachmentThumbnail(att, dim)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(url, "data:image/jpeg;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width != want || cfg.Height != want/2 {
			t.Fatal(cfg, err)
		}
	}
	att.ManagedPath = filepath.Join(t.TempDir(), "outside")
	if _, err = a.GetMemoAttachmentThumbnail(att, 0); err == nil {
		t.Fatal("outside attachment accepted")
	}
}

func TestTopProcessesBinding(t *testing.T) {
	a := runtimeApp(t)
	a.processReader = func() ([]hostmonitor.Process, error) {
		return []hostmonitor.Process{{PID: 1, CPU: 3}, {PID: 2, CPU: 10}, {PID: 3, CPU: 10, Memory: 42}}, nil
	}
	rows, err := a.GetHostProcessesTop(2)
	if err != nil || len(rows) != 2 || rows[0].PID != 3 || rows[1].PID != 2 {
		t.Fatal(rows, err)
	}
}

func TestProbeBatchBinding(t *testing.T) {
	a := runtimeApp(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer server.Close()
	data := "{\"mcpServers\":{\"a\":{\"type\":\"http\",\"url\":\"" + server.URL + "\"},\"b\":{\"type\":\"http\",\"url\":\"" + server.URL + "\"}}}"
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), ".claude.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	keys := []string{"a|claude:user", "b|claude:user", "a|claude:user"}
	scans := 0
	got, err := a.probeMCPBatch(keys, func(cli bool) mcp.Inventory { scans++; return a.GetMCPInventory(cli) })
	if err != nil || scans != 2 || len(got) != 2 || got[keys[0]].Status != "auth_required" {
		t.Fatal(scans, got, err)
	}
	cfg, err := config.Load()
	if err != nil || len(cfg.MCPMeta) != 2 {
		t.Fatal("batch persistence", err)
	}
	if got, err = a.ProbeMCPBatch(keys); err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	if _, err = a.ProbeMCPBatch([]string{"missing"}); err == nil {
		t.Fatal("missing target")
	}
}

func TestScanFailureEmptyAndSparseHealth(t *testing.T) {
	a := runtimeApp(t)
	good := t.TempDir()
	bad := filepath.Join(t.TempDir(), "gone")
	a.cfg.Directories = []config.Directory{{Path: bad, IsScriptDir: true}, {Path: good, IsScriptDir: true}}
	stale := filepath.Join(good, "old.sh")
	kept := filepath.Join(bad, "kept.sh")
	if err := a.store.Replace([]config.ScriptMeta{{Path: kept}, {Path: stale}}); err != nil {
		t.Fatal(err)
	}
	if rows, err := a.ScanAll(); err != nil || len(rows) != 1 || rows[0].Path != kept {
		t.Fatal("partial scan discarded useful cache", rows, err)
	}
	if _, ok := a.store.Get(kept); !ok {
		t.Fatal("failed scan lost cache")
	}
	if _, ok := a.store.Get(stale); ok {
		t.Fatal("stale script")
	}
	if _, err := a.GetScriptsByDir(bad); err == nil {
		t.Fatal("missing directory")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	if err := a.store.UpdateMeta(config.ScriptMeta{Path: stale, HealthURL: server.URL, Requires: []string{"hatch-missing-test-cli"}}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetScriptFavorite(stale, true); err != nil {
		t.Fatal(err)
	}
	if check := a.CheckScriptHealth(stale); !check.HealthOK || len(check.MissingDeps) != 1 {
		t.Fatal(check)
	}
	if _, err := a.GetScriptsByDir(good); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.store.Get(stale); ok {
		t.Fatal("empty directory did not reconcile")
	}
}

func TestServiceReconciliationRetainsLive(t *testing.T) {
	a := runtimeApp(t)
	dir := t.TempDir()
	pid := filepath.Join(dir, "external.pid")
	if err := os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, filepath.Base(dir)+"-fixture.sh")
	a.trackServices([]config.ScriptMeta{{Path: path, Type: config.TypeService, PidFile: pid}})
	a.trackServices(nil)
	if a.serviceSnapshot()[path] == nil {
		t.Fatal("lost running service")
	}
	if err := os.Remove(pid); err != nil {
		t.Fatal(err)
	}
	a.trackServices([]config.ScriptMeta{{Path: path, Type: config.TypeOneshot}})
	if a.serviceSnapshot()[path] != nil {
		t.Fatal("stale service")
	}
}

func TestScheduleScanCacheAndReplacement(t *testing.T) {
	a := runtimeApp(t)
	dir := t.TempDir()
	a.cfg.Directories = []config.Directory{{Path: dir, IsScriptDir: true}}
	path := filepath.Join(dir, "task.sh")
	write := func(file, spec string) {
		if err := os.WriteFile(file, []byte("#!/bin/sh\n# @hatch.schedule: "+spec+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "@every 1h")
	if _, err := a.GetScriptsByDir(dir); err != nil {
		t.Fatal(err)
	}
	a.scheduleMu.Lock()
	cached := a.scheduleCache[path]
	a.scheduleMu.Unlock()
	if cached.spec != "@every 1h" {
		t.Fatal("scan did not seed schedule cache")
	}
	for i := 0; i < 20; i++ {
		a.requestSchedules()
	}
	a.ApplyAllSchedules()
	if jobs := a.ListSchedules(); len(jobs) != 1 || jobs[0].Schedule != cached.spec {
		t.Fatal(jobs)
	}
	write(path+".tmp", "@every 2h")
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
	a.ApplyAllSchedules()
	if jobs := a.ListSchedules(); len(jobs) != 1 || jobs[0].Schedule != "@every 2h" {
		t.Fatal(jobs)
	}
}

func TestScanAvailabilityContract(t *testing.T) {
	a := runtimeApp(t)
	missing := filepath.Join(t.TempDir(), "missing")
	a.cfg.Directories = []config.Directory{{Path: missing, IsScriptDir: true}}
	if _, err := a.ScanAll(); err == nil {
		t.Fatal("total failure without cache")
	}
	if err := a.store.Replace([]config.ScriptMeta{{Path: filepath.Join(missing, "cached.sh")}}); err != nil {
		t.Fatal(err)
	}
	var warned bool
	if got, err := a.scanAll(func(event string, payload any) {
		rows, ok := payload.([]map[string]string)
		warned = event == "workbench:scan-warning" && ok && len(rows) == 1 && rows[0]["directory"] == missing && rows[0]["error"] != ""
	}); err != nil || len(got) != 1 || !warned {
		t.Fatal(got, err)
	}
	if err := a.store.Replace(nil); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.cfg.Directories = append(a.cfg.Directories, config.Directory{Path: t.TempDir(), IsScriptDir: true})
	a.mu.Unlock()
	if got, err := a.ScanAll(); err != nil || len(got) != 0 {
		t.Fatal("empty success rejected", err)
	}
}

func TestConfigFailureRestoresExternalFiles(t *testing.T) {
	a := runtimeApp(t)
	claude, _ := hooks.TargetPath(hooks.TargetClaude)
	codex, _ := hooks.TargetPath(hooks.TargetCodex)
	zsh := filepath.Join(os.Getenv("HOME"), ".zshrc")
	plist := autostart.Path()
	cfg := fsutil.AppDataPath("config.json")
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(cfg, "{")
	if _, err := a.ListHooks(); err == nil || a.cfg.HooksSeeded {
		t.Fatal("failed seed published")
	}
	for _, op := range []func() error{
		func() error { return a.SaveExports([]config.ExportVar{{Name: "FIXTURE", Value: "abc"}}) },
		func() error { return a.SetAutoLaunchEnabled(true) },
	} {
		if err := op(); err == nil || !strings.Contains(err.Error(), "已恢复") {
			t.Fatal(err)
		}
	}
	for _, path := range []string{claude, zsh, plist} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatal("created file survived", path, err)
		}
	}
	write(cfg, "{}")
	write(zsh, "# original\n")
	write(plist, "private launch options")
	if err := a.SaveHook(config.HookDef{ID: "fixture", Event: "Stop", Name: "Demo", Command: "true"}); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{hooks.TargetClaude, hooks.TargetCodex} {
		if err := a.SetHookEnabled("fixture", target, true); err != nil {
			t.Fatal(err)
		}
	}
	original := map[string]string{}
	for _, path := range []string{claude, codex, zsh, plist} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		original[path] = string(data)
	}
	write(cfg, "{")
	for _, op := range []func() error{
		func() error { return a.SetHookEnabled("fixture", hooks.TargetClaude, false) },
		func() error { return a.DeleteHook("fixture") },
		func() error { return a.AddDirectory("/fixture", "FIXTURE", true) },
		func() error { return a.SetAutoLaunchEnabled(false) },
	} {
		if err := op(); err == nil || !strings.Contains(err.Error(), "已恢复") {
			t.Fatal(err)
		}
		for path, want := range original {
			if b, err := os.ReadFile(path); err != nil || string(b) != want {
				t.Fatal("failed rollback", path, err)
			}
		}
	}
	write(cfg, "{}")
	write(codex, "{")
	if a.DeleteHook("fixture") == nil || len(a.GetConfig().Hooks) != 1 {
		t.Fatal("registry lost on client failure")
	}
	if b, _ := os.ReadFile(claude); string(b) != original[claude] {
		t.Fatal("first target not restored")
	}
	write(codex, original[codex])
	if err := a.DeleteHook("fixture"); err != nil || len(a.GetConfig().Hooks) != 0 {
		t.Fatal("retry", err)
	}
	for _, path := range []string{claude, codex} {
		if b, err := os.ReadFile(path); err != nil || bytes.Contains(b, []byte("fixture")) {
			t.Fatal("handler survived", path, err)
		}
	}
}

func TestBackupRecoveryDisarmsRuntime(t *testing.T) {
	a := runtimeApp(t)
	st, err := a.ensureMemoStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveMemo(memo.Item{ID: "alarm", ReminderAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	a.ScheduleMemoReminders()
	if err := a.ensureScheduler().Schedule("job", "@every 1h", func() {}); err != nil {
		t.Fatal(err)
	}
	previous := a.cfg
	a.scheduleMu.Lock()
	_, err = a.commitBackup(st, func(check func() error) (backup.CommitResult, error) {
		if err := check(); err != nil {
			t.Fatal(err)
		}
		return backup.CommitResult{State: backup.RecoveryRequired, Count: 1}, errors.New("injected rollback failure")
	})
	a.scheduleMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "人工恢复") || a.cfg != previous {
		t.Fatal(err)
	}
	a.ScheduleMemoReminders()
	a.ApplyAllSchedules()
	if a.memoReminders.Pending() != 0 || len(a.sched.List()) != 0 || a.ensureScheduler() != nil {
		t.Fatal("recovery armed timers")
	}
	if _, err := st.SaveMemo(memo.Item{ID: "write"}); !errors.Is(err, memo.ErrRecoveryRequired) {
		t.Fatal("recovery allowed writes", err)
	}
}

func TestBackupDisablesSchedulesAndFiltersPreScripts(t *testing.T) {
	a := runtimeApp(t)
	dir, out := t.TempDir(), t.TempDir()
	main, pre, external, link := filepath.Join(dir, "task.sh"), filepath.Join(dir, "pre.sh"), filepath.Join(out, "other.sh"), filepath.Join(dir, "alias.sh")
	for _, path := range []string{main, pre, external} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\n# @hatch.schedule: @daily 02:00\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(external, link); err != nil {
		t.Fatal(err)
	}
	a.cfg.Directories = []config.Directory{{Path: dir, IsScriptDir: true}}
	cfg := a.GetConfig()
	cfg.Directories = append(cfg.Directories, config.Directory{Path: out, IsScriptDir: true})
	cfg.TraceLogDir = out
	task := config.ScriptMeta{Path: main, Schedule: "@every 1s", PreScripts: []string{pre, external, link, "../escape"}}
	cfg.OverrideMeta[main] = task
	scripts := backupScripts{Scripts: []config.ScriptMeta{task, {Path: pre}, {Path: external, Schedule: "@every 1s"}, {Path: link}}}
	archive := filepath.Join(t.TempDir(), "fixture.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, v := range map[string]any{"config.json": cfg, "scripts.json": scripts} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(w).Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ImportBackup(archive); err != nil {
		t.Fatal(err)
	}
	loaded := loadTestConfig(t)
	if loaded.Directories[1].IsScriptDir || loaded.TraceLogDir == out || loaded.OverrideMeta[main].Schedule != "" || !loaded.OverrideMeta[main].ScheduleOverride {
		t.Fatal("untrusted configuration activated")
	}
	if got := a.scriptPreScripts(main); !slices.Equal(got, []string{pre}) {
		t.Fatal(got)
	}
	if m, ok := a.store.Get(main); !ok || !slices.Equal(m.PreScripts, []string{pre}) || len(a.store.All()) != 2 {
		t.Fatal("cache not sanitized")
	}
	if _, err := a.ScanAll(); err != nil {
		t.Fatal(err)
	}
	a.ApplyAllSchedules()
	if len(a.ListSchedules()) != 0 {
		t.Fatal("scan reactivated jobs")
	}
	fresh := NewApp()
	fresh.cfg = loaded
	fresh.store, err = store.ReloadStrict()
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.shutdown(context.Background())
	fresh.ApplyAllSchedules()
	if len(fresh.ListSchedules()) != 0 {
		t.Fatal("restart reactivated jobs")
	}
}

func TestTraceClearAndShutdownConcurrent(t *testing.T) {
	a := runtimeApp(t)
	if err := a.enterTrace(context.Background()); err != nil {
		t.Fatal(err)
	}
	cleared := make(chan error, 1)
	go func() { cleared <- a.clearTraces() }()
	closed := make(chan struct{})
	go func() { a.shutdown(context.Background()); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("shutdown waited for clear")
	}
	<-a.traceGate
	if err := <-cleared; err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(a.cfg.TraceLogDir, alias); err != nil {
		t.Fatal(err)
	}
	a.cfg.TraceLogDir = alias
	if _, err := a.CleanupDataDir("traces"); err == nil {
		t.Fatal("cleanup hid invalid trace root")
	}
}

func TestProbeBatchSkipsRemovedAndChanged(t *testing.T) {
	for _, replacement := range []string{"{}", `{"mcpServers":{"a":{"type":"http","url":"http://localhost/new"}}}`} {
		a := runtimeApp(t)
		path := filepath.Join(os.Getenv("HOME"), ".claude.json")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := os.WriteFile(path, []byte(replacement), 0600); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()
		if err := os.WriteFile(path, []byte("{\"mcpServers\":{\"a\":{\"type\":\"http\",\"url\":\""+srv.URL+"\"}}}"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := a.ProbeMCPBatch([]string{"a|claude:user"}); err != nil {
			t.Fatal(err)
		}
		if len(a.GetConfig().MCPMeta) != 0 {
			t.Fatal("stale probe revived overlay")
		}
	}
}
