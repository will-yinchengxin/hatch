package macos

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

func TestFindCLIAndVersion(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	bin := filepath.Join(dir, "hatch-test-tool")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'test 1.2.3\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := FindCLI("hatch-test-tool"); got != bin {
		t.Fatalf("FindCLI = %q, want %q", got, bin)
	}
	if got := CLIVersion(bin); got != "test 1.2.3" {
		t.Fatalf("CLIVersion = %q", got)
	}
}

func TestPIDAlive(t *testing.T) {
	proc := exec.Command("/bin/sleep", "30")
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = proc.Process.Kill()
		_ = proc.Wait()
	})
	if !PIDAlive(strconv.Itoa(proc.Process.Pid)) || PIDAlive("not a pid") {
		t.Fatal("PIDAlive should distinguish a live process from an invalid PID")
	}
}
