package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hatch/core/backup"
	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/memo"
	"hatch/workbench/store"
)

func workbenchArchive(t *testing.T, files map[string]any) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "restore.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(w).Encode(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func scheduledScript(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name+".sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n# @hatch.schedule: @every 1h\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRecoverySurvivesRestartAndBlocksScans(t *testing.T) {
	a := runtimeApp(t)
	dir := t.TempDir()
	job := scheduledScript(t, dir, "job")
	a.cfg.Directories = []config.Directory{{Path: dir, IsScriptDir: true}}
	if err := a.cfg.Save(); err != nil {
		t.Fatal(err)
	}
	var err error
	a.store, err = store.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.Replace([]config.ScriptMeta{{Path: job, Name: "preserve"}}); err != nil {
		t.Fatal(err)
	}
	cache := fsutil.AppDataPath("scripts.json")
	before, err := os.ReadFile(cache)
	if err != nil {
		t.Fatal(err)
	}
	alarm := memo.Item{ID: "alarm", ReminderAt: time.Now().Add(time.Hour).Unix()}
	if _, err := a.SaveMemo(alarm); err != nil {
		t.Fatal(err)
	}
	a.ApplyAllSchedules()
	if len(a.ListSchedules()) != 1 || a.memoReminders.Pending() != 1 {
		t.Fatal("fixture did not arm both timers")
	}
	a.scheduleMu.Lock()
	_, err = a.commitBackup(a.memoStore, func(check func() error) (backup.CommitResult, error) {
		return backup.CommitResult{State: backup.RecoveryRequired, Count: 1}, errors.New("rollback fixture")
	})
	a.scheduleMu.Unlock()
	if err == nil || !errors.Is(err, memo.ErrRecoveryRequired) {
		t.Fatal("expected recovery failure", err)
	}
	marker := fsutil.AppDataPath("recovery-required.json")
	if info, err := os.Lstat(marker); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe marker", err)
	}
	var state struct {
		At      time.Time
		Summary string
	}
	if data, err := os.ReadFile(marker); err != nil || json.Unmarshal(data, &state) != nil || state.At.IsZero() || !strings.Contains(state.Summary, "rollback fixture") {
		t.Fatal("marker missing failure details", err)
	}
	checkBlocked := func(app *App) {
		t.Helper()
		app.ApplyAllSchedules()
		app.ScheduleMemoReminders()
		if !app.recoveryRequired || app.ensureScheduler() != nil || len(app.ListSchedules()) != 0 || app.memoReminders.Pending() != 0 {
			t.Fatal("recovery barriers missing")
		}
		if _, err := app.SaveMemo(alarm); !errors.Is(err, memo.ErrRecoveryRequired) {
			t.Fatal("memo writes resumed", err)
		}
		if _, err := app.ScanAll(); !errors.Is(err, errScanRecovery) {
			t.Fatal("full scan admitted", err)
		}
		if _, err := app.GetScriptsByDir(dir); !errors.Is(err, errScanRecovery) {
			t.Fatal("directory scan admitted", err)
		}
		if after, err := os.ReadFile(cache); err != nil || !bytes.Equal(before, after) {
			t.Fatal("recovery cache overwritten", err)
		}
	}
	checkBlocked(a)
	fresh := NewApp()
	fresh.startup(context.Background())
	defer fresh.shutdown(context.Background())
	checkBlocked(fresh)
	if _, err := fresh.ImportBackup(workbenchArchive(t, map[string]any{"scripts.json": backupScripts{}, "memos.json": memo.Data{}})); err == nil {
		t.Fatal("partial recovery accepted")
	}
	checkBlocked(fresh)
	if _, err := os.Lstat(marker); err != nil {
		t.Fatal("partial recovery cleared marker", err)
	}
	full := workbenchArchive(t, map[string]any{"scripts.json": backupScripts{}, "config.json": a.GetConfig(), "memos.json": memo.Data{Memos: []memo.Item{alarm}}})
	if _, err := fresh.ImportBackup(full); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(marker); !os.IsNotExist(err) || fresh.recoveryRequired || fresh.memoReminders.Pending() != 1 {
		t.Fatal("full recovery did not resume", err)
	}
	if _, err := fresh.ScanAll(); err != nil {
		t.Fatal(err)
	}
	fresh.ApplyAllSchedules()
	if fresh.ensureScheduler() == nil || len(fresh.ListSchedules()) != 0 {
		t.Fatal("scheduler unavailable or unconfirmed job active")
	}
}

func TestScriptsOnlyImportPreservesLocalSchedules(t *testing.T) {
	a := runtimeApp(t)
	dir := t.TempDir()
	a.cfg.Directories = []config.Directory{{Path: dir, IsScriptDir: true}}
	local := scheduledScript(t, dir, "local")
	same := scheduledScript(t, dir, "same")
	changed := scheduledScript(t, dir, "changed")
	for _, path := range []string{local, same, changed} {
		a.cfg.OverrideMeta[path] = config.ScriptMeta{Path: path, ScheduleOverride: true, Schedule: "@every 2h", Favorite: true}
	}
	if _, err := a.ScanAll(); err != nil {
		t.Fatal(err)
	}
	a.ApplyAllSchedules()
	if len(a.ListSchedules()) != 3 {
		t.Fatal("missing fixture schedules")
	}
	added := scheduledScript(t, dir, "new")
	unchanged, ok := a.store.Get(same)
	if !ok {
		t.Fatal("fixture cache missing")
	}
	imported := backupScripts{Scripts: []config.ScriptMeta{unchanged, {Path: changed, Name: "changed", Schedule: "@every 1s"}, {Path: added}}}
	if _, err := a.ImportBackup(workbenchArchive(t, map[string]any{"scripts.json": imported})); err != nil {
		t.Fatal(err)
	}
	cfg := loadTestConfig(t)
	for _, path := range []string{local, same} {
		ov := cfg.OverrideMeta[path]
		if !ov.Favorite || !ov.ScheduleOverride || ov.Schedule != "@every 2h" {
			t.Fatal("local schedule lost", path)
		}
	}
	for _, path := range []string{changed, added} {
		if ov := cfg.OverrideMeta[path]; !ov.ScheduleOverride || ov.Schedule != "" {
			t.Fatal("import not disarmed", path)
		}
	}
	for round := 0; round < 2; round++ {
		if round == 1 {
			if _, err := a.ScanAll(); err != nil {
				t.Fatal(err)
			}
			a.ApplyAllSchedules()
		}
		jobs := a.ListSchedules()
		if len(jobs) != 2 {
			t.Fatalf("round %d: %+v", round, jobs)
		}
		for _, j := range jobs {
			if (j.Path != local && j.Path != same) || j.Schedule != "@every 2h" {
				t.Fatal("unexpected job", j)
			}
		}
	}
}

func TestConfigImportDisablesUncachedHeadersAndPrunesOverrides(t *testing.T) {
	for _, kind := range []string{"absent", "empty", "partial"} {
		t.Run(kind, func(t *testing.T) {
			a := runtimeApp(t)
			dir, outside := t.TempDir(), t.TempDir()
			header := scheduledScript(t, dir, "uncached")
			known := scheduledScript(t, dir, "known")
			external := scheduledScript(t, outside, "outside")
			link := filepath.Join(dir, "link.sh")
			if err := os.Symlink(external, link); err != nil {
				t.Fatal(err)
			}
			a.cfg.Directories = []config.Directory{{Path: dir, IsScriptDir: true}}
			cfg := a.GetConfig()
			cfg.Directories = append(cfg.Directories, config.Directory{Path: outside, IsScriptDir: true})
			invalid := []string{external, link, "../escape", filepath.Join(dir, "missing.sh")}
			for _, path := range invalid {
				cfg.OverrideMeta[path] = config.ScriptMeta{Path: path, Schedule: "@every 1s"}
			}
			cfg.OverrideMeta[known] = config.ScriptMeta{Path: known, Schedule: "@every 1s", Favorite: true}
			files := map[string]any{"config.json": cfg}
			switch kind {
			case "empty":
				files["scripts.json"] = backupScripts{Scripts: []config.ScriptMeta{}}
			case "partial":
				files["scripts.json"] = backupScripts{Scripts: []config.ScriptMeta{{Path: known}}}
			}
			if _, err := a.ImportBackup(workbenchArchive(t, files)); err != nil {
				t.Fatal(err)
			}
			saved := loadTestConfig(t)
			for _, path := range invalid {
				if _, exists := saved.OverrideMeta[path]; exists {
					t.Fatal("invalid override retained", path)
				}
			}
			if !saved.OverrideMeta[known].Favorite || !saved.OverrideMeta[header].ScheduleOverride {
				t.Fatal("missing staged metadata")
			}
			scanned, err := a.ScanAll()
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range scanned {
				if (m.Path == header || m.Path == known) && m.Schedule != "" {
					t.Fatal("header visible after scan", m.Path)
				}
			}
			a.ApplyAllSchedules()
			if len(a.ListSchedules()) != 0 {
				t.Fatal("header silently scheduled")
			}
		})
	}
}
