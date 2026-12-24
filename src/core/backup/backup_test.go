package backup

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hatch/core/fsutil"
)

func TestImportSkipsEntriesEscapingSkillsDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	skills := filepath.Join(dir, "skills")
	zipPath := filepath.Join(dir, "b.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range map[string]string{
		"skills/ok/SKILL.md": "ok",
		"skills/../../evil":  "evil",
	} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	zw.Close()
	f.Close()

	n, err := Import(zipPath, skills)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("restored %d files, want 1", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "..", "evil")); err == nil {
		t.Fatal("zip entry escaped the skills dir")
	}
	if _, err := os.Stat(filepath.Join(skills, "ok", "SKILL.md")); err != nil {
		t.Fatal("valid skill entry not restored")
	}
}

func TestExportImportRoundTripKeepsSkillsLayout(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	skills := filepath.Join(dir, "skills")
	if err := os.MkdirAll(filepath.Join(skills, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skills, "demo", "SKILL.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Export(dir, skills)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name != "skills/demo/SKILL.md" && f.Name != "config.json" && f.Name != "scripts.json" {
			t.Fatalf("unexpected entry %q", f.Name)
		}
	}
	zr.Close()

	restored := filepath.Join(dir, "restored")
	if _, err := Import(res.Path, restored); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(restored, "demo", "SKILL.md")); err != nil {
		t.Fatal("skill not restored to <skillsDir>/demo/SKILL.md")
	}
}

func TestImportAcceptsLegacyNestedSkills(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "old.zip")
	f, _ := os.Create(zipPath)
	zw := zip.NewWriter(f)
	for _, name := range []string{"skills/skills/a/SKILL.md", "skills/skills/b/SKILL.md"} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte("x"))
	}
	zw.Close()
	f.Close()

	skills := filepath.Join(dir, "skills")
	if _, err := Import(zipPath, skills); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "b"} {
		if _, err := os.Stat(filepath.Join(skills, n, "SKILL.md")); err != nil {
			t.Fatalf("legacy entry %s not restored at the top level", n)
		}
	}
	if _, err := os.Stat(filepath.Join(skills, "skills")); err == nil {
		t.Fatal("legacy zip created a nested skills/skills dir")
	}
}

func TestBackupRoundTripRestoresPrivateAppData(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", root)
	hatchDir := fsutil.AppDataPath()
	files := map[string]string{
		"config.json":             "{}",
		"memos.json":              `{"memos":[],"vocab":[]}`,
		"memo-files/example.txt":  "attachment",
		"mcp-parked/example.json": "parked entry",
	}
	for name, body := range files {
		path := filepath.Join(hatchDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	result, err := Export(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if result.NumFiles != len(files) {
		t.Fatalf("exported %d files, want %d", result.NumFiles, len(files))
	}
	info, err := os.Stat(result.Path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected a private backup archive: %v, %v", info, err)
	}
	for name := range files {
		if err := os.Remove(filepath.Join(hatchDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	n, err := Import(result.Path, "")
	if err != nil || n != len(files) {
		t.Fatalf("restored %d files: %v", n, err)
	}
	for name, want := range files {
		path := filepath.Join(hatchDir, name)
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("invalid restored file %s: %v", name, err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("expected a private file %s: %v, %v", name, info, err)
		}
	}
}

func TestZIPBudgetsAndStaging(t *testing.T) {
	large := &zip.File{FileHeader: zip.FileHeader{UncompressedSize64: maxFileBytes}}
	tooLarge := &zip.File{FileHeader: zip.FileHeader{UncompressedSize64: maxFileBytes + 1}}
	for _, files := range [][]*zip.File{{tooLarge}, {large, large, large, large, large}, make([]*zip.File, maxEntries+1)} {
		if CheckZIP(files) == nil {
			t.Fatal("accepted oversized archive")
		}
	}
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	dst := filepath.Join(dir, "data")
	if err := os.WriteFile(dst, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "restore.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for _, name := range []string{"data", "other"} {
		out, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		out.Write([]byte("new"))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	plan, err := PrepareTree(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer plan.Close()
	check := func() {
		if b, _ := os.ReadFile(dst); string(b) != "old" {
			t.Fatal("destination changed")
		}
	}
	check()
	if err := os.Remove(plan.files[1].temp); err != nil {
		t.Fatal(err)
	}
	if n, err := plan.Commit(); n.State != RolledBack || n.Count != 0 || err == nil {
		t.Fatalf("partial commit %+v %v", n, err)
	}
	check()
}

func TestCommitCheckedThreeStates(t *testing.T) {
	for _, want := range []CommitState{Committed, RolledBack, RecoveryRequired} {
		root := t.TempDir()
		dir, err := os.MkdirTemp(root, ".hatch-restore-*")
		if err != nil {
			t.Fatal(err)
		}
		dst, tmp := filepath.Join(root, "file"), filepath.Join(dir, "new")
		if err := os.WriteFile(dst, []byte("before"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tmp, []byte("after"), 0600); err != nil {
			t.Fatal(err)
		}
		p := &Prepared{dirs: map[string]string{root: dir}, files: []stagedFile{{root, dst, tmp, false}}}
		injected := errors.New("load failed")
		result, err := p.CommitChecked(func() error {
			if want == Committed {
				return nil
			}
			if want == RecoveryRequired {
				if err := os.Remove(dst); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(dst, 0700); err != nil {
					t.Fatal(err)
				}
			}
			return injected
		})
		p.Close()
		if result.State != want || (want == Committed) != (err == nil) {
			t.Fatal(result, err)
		}
		if want != Committed && !errors.Is(err, injected) {
			t.Fatal("lost cause")
		}
		read, expected := dst, "before"
		if want == Committed {
			expected = "after"
		}
		if want == RecoveryRequired {
			read = tmp + ".old"
		}
		if data, err := os.ReadFile(read); err != nil || string(data) != expected {
			t.Fatal("wrong evidence", read, err)
		}
	}
}
