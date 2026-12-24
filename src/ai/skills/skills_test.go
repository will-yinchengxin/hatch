package skills

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

func TestImportFromSkipsNonSkillDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	src := filepath.Join(home, ".claude", "skills")
	write := func(rel, body string) {
		p := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("real/SKILL.md", "---\nname: real\n---\n")
	write(".trash/old/SKILL.md", "---\nname: old\n---\n")
	write(".system/sys/SKILL.md", "---\nname: sys\n---\n")
	write("synced/bucket/data.json", "{}")
	write(".DS_Store", "")

	st := Store{Dir: filepath.Join(home, "master")}
	if err := os.MkdirAll(st.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := st.ImportFrom(TargetClaude)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Imported) != 1 || r.Imported[0] != "real" {
		t.Fatalf("imported = %v, want [real]", r.Imported)
	}
	if len(r.Skipped) != 0 || len(r.Conflicts) != 0 {
		t.Fatalf("skipped = %v, conflicts = %v, want none", r.Skipped, r.Conflicts)
	}
	entries, _ := os.ReadDir(st.Dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	if len(names) != 1 || names[0] != "real" {
		t.Fatalf("master dir = %v, want [real]", names)
	}
}

func TestAntigravitySkillLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store, err := Open(filepath.Join(home, "master"))
	if err != nil {
		t.Fatal(err)
	}
	const skill = "hatch-fixture"
	if err := store.Save(skill, "# Fixture\n"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".gemini", "config", "skills")
	list, err := store.List()
	if err != nil || len(list) != 1 || CountStats(list).Antigravity != 0 {
		t.Fatalf("initial list: %+v %v", list, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("read should not create the Antigravity directory: %v", err)
	}
	if err := store.SetSync(skill, "antigravity", true); err != nil {
		t.Fatal(err)
	}
	list, err = store.List()
	if err != nil || len(list) != 1 || !list[0].InAntigravity || CountStats(list).Antigravity != 1 {
		t.Fatalf("synced list: %+v %v", list, err)
	}
	path := filepath.Join(dir, skill, "SKILL.md")
	if err := os.WriteFile(path, []byte("# Updated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := store.ImportFrom("antigravity")
	if err != nil || len(result.Conflicts) != 1 {
		t.Fatalf("import: %+v %v", result, err)
	}
	if err := store.ResolveConflict(skill, "antigravity", true); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Content(skill); err != nil || got != "# Updated\n" {
		t.Fatalf("resolved content: %q %v", got, err)
	}
	if err := store.DeleteEverywhere(skill); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || store.Exists(skill) {
		t.Fatalf("delete everywhere left skill behind: %v", err)
	}
}

func TestSkillRootProtection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	st := Store{Dir: t.TempDir()}
	if err := st.Save("safe", "body"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSync("safe", TargetClaude, true); err != nil {
		t.Fatal(err)
	}
	dir, _ := targetPath(TargetClaude)
	for _, name := range []string{"", " ", ".", "..", "../x", "a/b", "a\\b", "a\x00b", "a\nb", "\u0085x"} {
		if !InvalidName(name) || st.DeleteEverywhere(name) == nil || st.Delete(name) == nil || st.SetSync(name, TargetClaude, false) == nil || removeSkill(st.Dir, name) == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	for _, root := range []string{dir, st.Dir} {
		if _, err := os.Stat(filepath.Join(root, "safe", "SKILL.md")); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.DeleteEverywhere("safe"); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{dir, st.Dir} {
		if _, err := os.Stat(filepath.Join(root, "safe")); !os.IsNotExist(err) {
			t.Fatal("skill still present")
		}
	}
}

func TestSkillsPreflightAndWriteLinks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	st := Store{Dir: t.TempDir()}
	if err := st.Save("demo", "original"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSync("demo", TargetClaude, true); err != nil {
		t.Fatal(err)
	}
	client, _ := targetPath(TargetClaude)
	other, _ := targetPath(TargetCodex)
	if err := os.MkdirAll(filepath.Join(other, "demo"), 0700); err != nil {
		t.Fatal(err)
	}
	if st.DeleteEverywhere("demo") == nil {
		t.Fatal("deleted unmanaged directory")
	}
	if _, err := os.Stat(filepath.Join(client, "demo", "SKILL.md")); err != nil {
		t.Fatal("partial deletion", err)
	}
	for _, name := range []string{".system", ".trash", "synced"} {
		if st.DeleteEverywhere(name) == nil {
			t.Fatal(name)
		}
	}
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(st.Dir, alias); err != nil {
		t.Fatal(err)
	}
	linked := Store{Dir: alias}
	if linked.Delete("demo") == nil || linked.Save("demo", "bad") == nil {
		t.Fatal("followed root")
	}
	if err := os.Symlink(filepath.Join(st.Dir, "demo"), filepath.Join(st.Dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if st.Save("linked", "bad") == nil {
		t.Fatal("followed directory")
	}
	if err := os.Mkdir(filepath.Join(st.Dir, "bad"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(st.Dir, "demo", "SKILL.md"), filepath.Join(st.Dir, "bad", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if st.Save("bad", "bad") == nil || st.Delete("bad") == nil {
		t.Fatal("followed marker")
	}
	if got, err := st.Content("demo"); err != nil || got != "original" {
		t.Fatal(got, err)
	}
}

func TestContentAndSyncRefuseExternalLinks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	st := Store{Dir: t.TempDir()}
	if err := st.Save("demo", "original"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSync("demo", TargetClaude, true); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(outside, []byte("private data"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(st.Dir, alias); err != nil {
		t.Fatal(err)
	}
	if got, err := (Store{Dir: alias}).Content("demo"); err == nil || got != "" {
		t.Fatal("followed store link")
	}
	if err := os.Symlink(filepath.Join(st.Dir, "demo"), filepath.Join(st.Dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Content("alias"); err == nil || got != "" {
		t.Fatal("followed skill directory link")
	}
	if err := st.Save("demo", "updated"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(st.Dir, "demo")
	if err := os.Mkdir(filepath.Join(dir, "refs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "refs", "file")); err != nil {
		t.Fatal(err)
	}
	if st.SetSync("demo", TargetClaude, true) == nil {
		t.Fatal("copied linked file")
	}
	client, err := targetPath(TargetClaude)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := (Store{Dir: client}).Content("demo"); err != nil || got != "original" {
		t.Fatal("previous copy lost", err)
	}
	if _, err := os.Lstat(filepath.Join(client, "demo", "refs", "file")); !os.IsNotExist(err) {
		t.Fatal("external file leaked", err)
	}
	marker := filepath.Join(dir, "SKILL.md")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, marker); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Content("demo"); err == nil || got != "" {
		t.Fatal("read external marker")
	}
}
