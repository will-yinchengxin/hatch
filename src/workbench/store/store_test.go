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
