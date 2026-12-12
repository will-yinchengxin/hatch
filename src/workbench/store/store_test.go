package store

import (
	"os"
	"path/filepath"
	"testing"

	"hatch/core/config"
)

func TestStorePersistenceAndOwnership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scripts.json")
	s, err := NewWithPath(path)
	if err != nil {
		t.Fatal(err)
	}
	meta := config.ScriptMeta{Path: "task", Args: []config.ArgDef{}, Env: map[string]string{"value": "old"}}
	if err := s.Replace([]config.ScriptMeta{meta}); err != nil {
		t.Fatal(err)
	}
	meta.Env["value"] = "new"
	s.All()[0].Env["value"] = "changed through output"
	if got := s.All()[0].Env["value"]; got != "old" {
		t.Fatalf("store shares caller memory: %s", got)
	}
	if err := s.UpdateMeta(meta); err != nil {
		t.Fatal(err)
	}
	loaded, err := NewWithPath(path)
	if err != nil {
		t.Fatal(err)
	}
	scripts := loaded.All()
	if len(scripts) != 1 || scripts[0].Env["value"] != "new" || scripts[0].Args == nil {
		t.Fatalf("unexpected loaded metadata: %+v", scripts)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected a private store file: %v, %v", info, err)
	}
}

func TestFailedUpdateKeepsPreviousState(t *testing.T) {
	root := t.TempDir()
	s, err := NewWithPath(filepath.Join(root, "scripts.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Replace([]config.ScriptMeta{{Path: "task", Name: "old"}}); err != nil {
		t.Fatal(err)
	}
	s.path = root // an atomic file replacement cannot replace a directory
	if err := s.UpdateMeta(config.ScriptMeta{Path: "task", Name: "new"}); err == nil {
		t.Fatal("expected persistence failure")
	}
	if err := s.Replace(nil); err == nil {
		t.Fatal("expected replace to fail")
	}
	if got := s.All(); len(got) != 1 || got[0].Name != "old" {
		t.Fatalf("failed write changed memory: %+v", got)
	}
}

func TestUpdateMetasPreservesOrderAndCommitsTogether(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "scripts.json")
	s, err := NewWithPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Replace([]config.ScriptMeta{{Path: "other"}, {Path: "a"}, {Path: "a", Name: "second"}}); err != nil {
		t.Fatal(err)
	}
	b := config.ScriptMeta{Path: "b", Env: map[string]string{"key": "initial"}, Args: []config.ArgDef{}}
	if err := s.UpdateMetas([]config.ScriptMeta{b, {Path: "a", Name: "updated"}, {Path: "c"}, b}); err != nil {
		t.Fatal(err)
	}
	b.Env["key"] = "changed"
	s.path = root
	if err := s.UpdateMetas(nil); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateMetas([]config.ScriptMeta{{Path: "a"}, {Path: "d"}}); err == nil {
		t.Fatal("expected failed write")
	}
	reloaded, err := NewWithPath(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, snapshot := range []*Store{s, reloaded} {
		got := snapshot.All()
		if len(got) != 5 || got[0].Path != "other" || got[1].Name != "updated" || got[2].Name != "second" || got[3].Path != "b" || got[3].Env["key"] != "initial" || got[3].Args == nil || got[4].Path != "c" {
			t.Fatalf("unexpected snapshot: %+v", got)
		}
	}
}
