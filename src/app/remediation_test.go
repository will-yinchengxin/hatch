package app

import (
	"context"
	"hatch/memo"
	"hatch/workbench/executor"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"hatch/core/config"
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
	original := filepath.Join(a.cfg.Memo.FilesDir, "saved-file")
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
	if !ok || len(st.AllVocab()) != 1 || restored.Attachments[0].ManagedPath != filepath.Join(dest, "saved-file") {
		t.Fatalf("memo store wasn't restored: %+v", restored)
	}
	if len(a.ListSchedules()) != 1 || a.services[script] == nil || a.memoTimers[item.ID] == nil {
		t.Fatal("restored runtime state is incomplete")
	}
	a.shutdown(context.Background())
	a.ApplyAllSchedules()
	a.ScheduleMemoReminders()
	if len(a.ListSchedules()) != 0 || len(a.memoTimers) != 0 {
		t.Fatal("shutdown allowed pending schedules or reminders")
	}
}
