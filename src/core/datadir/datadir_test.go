package datadir

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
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

func TestCleanStaleGroups(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("/bin/sleep", "10")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	for name, v := range map[string]string{"live.pid": strconv.Itoa(cmd.Process.Pid) + "\n{}", "bad.pid": "1", "stale.pid": "999999999"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ext := filepath.Join(t.TempDir(), "external.pid")
	if err := os.WriteFile(ext, []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ext, filepath.Join(dir, "link.pid")); err != nil {
		t.Fatal(err)
	}
	cleanStalePIDs(dir)
	for _, name := range []string{"bad.pid", "stale.pid"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal(name)
		}
	}
	for _, name := range []string{"live.pid", "link.pid"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDesktopBackupsOnlyDirectZIP(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"hatch-backup-a.zip", "hatch-backup-a.tmp", "nested/hatch-backup-b.zip", "unrelated.zip"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	e := Entry{Key: "backups", Path: dir}
	stat(&e)
	if e.FileCount != 1 || e.TotalBytes != int64(len("hatch-backup-a.zip")) {
		t.Fatal(e)
	}
}
