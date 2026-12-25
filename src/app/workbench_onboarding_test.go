package app

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/workbench/scanner"
)

func TestDiagnoseAndMakeExecutable(t *testing.T) {
	a := runtimeApp(t)
	dir, outside := t.TempDir(), t.TempDir()
	a.cfg.Directories = []config.Directory{{Path: dir, IsScriptDir: true}, {Path: outside}}
	if _, err := a.DiagnoseScriptDir(outside); err == nil {
		t.Fatal("export-only dir accepted")
	}
	write := func(dir, name, content string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first := write(dir, "a.sh", "echo hello", 0640)
	second := write(dir, "b", "#!/bin/sh\nexit 0", 0601)
	ready := write(dir, "c.py", "print('ok')", 0755)
	write(dir, ".ignored.sh", "", 0644)
	write(dir, "data.json", "{}", 0644)
	write(dir, "binary", "\x00\x01", 0600)
	other := write(outside, "else.sh", "", 0600)
	for _, name := range []string{".hidden", "d1", "d2", "d3", "d4", "d5", "d6"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "d1"), "nested.sh", "", 0600)
	link := filepath.Join(dir, "escape.sh")
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, alias); err != nil {
		t.Fatal(err)
	}
	got, err := a.DiagnoseScriptDir(dir)
	if err != nil || !got.Exists || got.Dir != dir || got.TotalFiles != 5 || got.ScriptCount != 3 ||
		!slices.Equal(got.NonExecFiles, []string{first, second}) || got.SubdirCount != 6 || !slices.Equal(got.SubdirSample, []string{"d1", "d2", "d3", "d4", "d5"}) {
		t.Fatalf("diagnosis: %+v %v", got, err)
	}
	a.cfg.Directories = append(a.cfg.Directories, config.Directory{Path: alias, IsScriptDir: true})
	if _, err := a.DiagnoseScriptDir(alias); err == nil {
		t.Fatal("diagnosed symlink directory")
	}
	if _, err := a.CreateSampleScript(alias); err == nil {
		t.Fatal("created through symlink")
	}
	candidates := got.NonExecCandidates
	if len(candidates) != 2 || candidates[0].Path != first || candidates[1].Path != second {
		t.Fatal(candidates)
	}
	for _, bad := range []string{other, dir, link, filepath.Join(alias, "else.sh"), dir + "/d1/../a.sh", filepath.Join(dir, "missing")} {
		if n, err := a.MakeScriptsExecutable([]scanner.ExecCandidate{candidates[0], {Path: bad}}); err == nil || n != 0 {
			t.Fatal("unsafe batch", bad, n, err)
		}
	}
	check := func(path string, want os.FileMode) {
		t.Helper()
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Fatal("wrong permissions", path, info, err)
		}
	}
	check(first, 0640)
	check(other, 0600)
	if n, err := a.MakeScriptsExecutable([]scanner.ExecCandidate{candidates[0], candidates[0], candidates[1]}); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	check(first, 0740)
	check(second, 0701)
	check(ready, 0755)
	if n, err := a.MakeScriptsExecutable(candidates); err != nil || n != 0 {
		t.Fatal("not idempotent", n, err)
	}
	if got, err := a.DiagnoseScriptDir(dir); err != nil || len(got.NonExecFiles) != 0 {
		t.Fatal("stale diagnosis", got, err)
	}
}

func TestCreateSampleScript(t *testing.T) {
	a := runtimeApp(t)
	dir := filepath.Join(os.Getenv("HOME"), "HatchScripts")
	if _, err := a.CreateSampleScript(dir); err == nil {
		t.Fatal("unconfigured path accepted")
	}
	path, err := a.CreateSampleScript("")
	if err != nil || path != filepath.Join(dir, "hello-hatch.sh") {
		t.Fatal(path, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0755 {
		t.Fatal(info, err)
	}
	scripts, err := scanner.ScanDir(dir, nil)
	if err != nil || len(scripts) != 1 {
		t.Fatal(scripts, err)
	}
	s := scripts[0]
	if s.Name == "" || s.Name == "hello-hatch" || s.Desc == "" || len(s.Args) != 1 || len(s.Presets) != 1 {
		t.Fatal("annotations", s)
	}
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ dir, base string }{
		{dir, "hello-hatch-2.sh"}, {"", "hello-hatch-3.sh"},
	} {
		got, err := a.CreateSampleScript(tc.dir)
		if err != nil || got != filepath.Join(dir, tc.base) {
			t.Fatal(got, err)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
		t.Fatal("overwrote file", err)
	}
	dirs := loadTestConfig(t).Directories
	if len(dirs) != 1 || !dirs[0].IsScriptDir || dirs[0].Path != dir {
		t.Fatal("directory registration", dirs)
	}
}

func TestSampleRejectsRedirectedDefault(t *testing.T) {
	a := runtimeApp(t)
	dir := filepath.Join(os.Getenv("HOME"), "HatchScripts")
	outside := t.TempDir()
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateSampleScript(""); err == nil || len(a.GetConfig().Directories) != 0 {
		t.Fatal("accepted redirected default")
	}
	if files, err := os.ReadDir(outside); err != nil || len(files) != 0 {
		t.Fatal("wrote outside default", err)
	}
}

func TestPreviewSchedule(t *testing.T) {
	a := NewApp()
	if got := a.PreviewSchedule(""); got != (SchedulePreview{Valid: true}) {
		t.Fatal(got)
	}
	if got := a.PreviewSchedule("@daily 25:00"); got.Valid || got.Error == "" || got.NextRun != 0 {
		t.Fatal(got)
	}
	start := time.Now().Unix()
	got := a.PreviewSchedule("@every 5m")
	if !got.Valid || got.Error != "" || got.NextRun < start+300 || got.NextRun > time.Now().Unix()+300 || a.sched != nil {
		t.Fatal(got)
	}
}

func TestSampleDoesNotAuthorizeExistingScriptsOrExports(t *testing.T) {
	for _, export := range []bool{true, false} {
		t.Run(map[bool]string{true: "export", false: "scheduled"}[export], func(t *testing.T) {
			a := runtimeApp(t)
			dir := filepath.Join(os.Getenv("HOME"), "HatchScripts")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if export {
				a.cfg.Directories = []config.Directory{{Path: "~/HatchScripts", ExportName: "MY_VAR"}}
			} else {
				if err := os.WriteFile(filepath.Join(dir, "job.sh"), []byte("#!/bin/sh\n# @hatch.schedule: @every 1m\n"), 0755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(dir+"-Demo", 0700); err != nil {
				t.Fatal(err)
			}
			path, err := a.CreateSampleScript("")
			if err != nil || path != filepath.Join(dir+"-Demo-2", "hello-hatch.sh") {
				t.Fatal(path, err)
			}
			saved := loadTestConfig(t).Directories
			if _, err := scanner.ConfiguredDir(dir, saved); err == nil {
				t.Fatal("implicitly authorized old directory")
			}
			if export && (len(saved) != 2 || saved[0].Path != "~/HatchScripts" || saved[0].ExportName != "MY_VAR") {
				t.Fatal(saved)
			}
			if _, err := scanner.ConfiguredDir(filepath.Dir(path), saved); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSampleRollsBackConfigFailure(t *testing.T) {
	a := runtimeApp(t)
	if err := a.cfg.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fsutil.AppDataPath("config.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(os.Getenv("HOME"), "HatchScripts")
	if _, err := a.CreateSampleScript(""); err == nil || len(a.GetConfig().Directories) != 0 {
		t.Fatal("published failed write")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("left new directory", err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateSampleScript(""); err == nil {
		t.Fatal("accepted broken config")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("did not preserve empty directory", entries, err)
	}
}

func TestSampleRejectsPhysicalExportAlias(t *testing.T) {
	for _, alsoScript := range []bool{false, true} {
		t.Run(map[bool]string{false: "export", true: "script-and-export"}[alsoScript], func(t *testing.T) {
			a := runtimeApp(t)
			dir := filepath.Join(os.Getenv("HOME"), "HatchScripts")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(os.Getenv("HOME"), "hatchscripts")
			if _, err := os.Stat(alias); os.IsNotExist(err) {
				// Exercise the same Stat identity comparison on case-sensitive volumes.
				if err := os.Symlink(dir, alias); err != nil {
					t.Fatal(err)
				}
			}
			if alsoScript {
				a.cfg.Directories = []config.Directory{{Path: dir, IsScriptDir: true}}
			}
			a.cfg.Directories = append(a.cfg.Directories, config.Directory{Path: "~/hatchscripts", ExportName: "EXPORTED"})
			before := slices.Clone(a.cfg.Directories)
			got, err := a.CreateSampleScript("")
			if err != nil || got != filepath.Join(dir+"-Demo", "hello-hatch.sh") {
				t.Fatal(got, err)
			}
			if entries, err := os.ReadDir(alias); err != nil || len(entries) != 0 {
				t.Fatal("wrote to exported directory", err)
			}
			want := append(before, config.Directory{Path: dir + "-Demo", IsScriptDir: true})
			if saved := loadTestConfig(t).Directories; !slices.Equal(saved, want) {
				t.Fatal("changed exported directory", saved)
			}
		})
	}
}
