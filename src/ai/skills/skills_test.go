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
