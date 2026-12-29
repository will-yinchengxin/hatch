package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"hatch/core/config"
)

func TestReplaceUnchangedPreservesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scripts.json")
	st, err := NewWithPath(path)
	if err != nil {
		t.Fatal(err)
	}
	rows := []config.ScriptMeta{{Path: "/s", Env: map[string]string{"v": "test"}}}
	if err := st.Replace(rows); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1000, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Replace(st.All()); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(old) {
		t.Fatal("unchanged scan wrote cache", err)
	}
	rows[0].Args = []config.ArgDef{}
	if err := st.Replace(rows); err != nil {
		t.Fatal(err)
	}
	if st.All()[0].Args == nil {
		t.Fatal("empty args must differ from nil")
	}
}
