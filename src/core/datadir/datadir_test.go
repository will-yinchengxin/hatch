package datadir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInventoryCountsRunsAndCleanupLeavesOtherFiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	runs := t.TempDir()
	for _, filename := range []string{"run.json", "run.log", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(runs, filename), []byte("abc"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, entry := range Inventory(Locations{HatchDir: t.TempDir(), RunsDir: runs}) {
		if entry.Key == "runs" && (!entry.Exists || !entry.Cleanable || entry.FileCount != 3 || entry.TotalBytes != 9) {
			t.Fatalf("unexpected run inventory: %+v", entry)
		}
	}
	CleanRunHistory(runs)
	remaining, err := os.ReadDir(runs)
	if err != nil || len(remaining) != 1 || remaining[0].Name() != "notes.txt" {
		t.Fatalf("unexpected remaining files: %v (%v)", remaining, err)
	}
}
