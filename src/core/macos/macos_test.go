package macos

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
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

func TestReservedGroupsAndAsyncReaping(t *testing.T) {
	for _, v := range []int{-1, 0, 1, 4294967297} {
		if ProcessGroupAlive(v) {
			t.Fatalf("unsafe group %d", v)
		}
		if _, err := ParsePID(strconv.Itoa(v)); err == nil {
			t.Fatalf("unsafe PID %d", v)
		}
	}
	cmd := exec.Command("/usr/bin/true")
	if err := startAsync(cmd); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(3 * time.Second)
	for syscall.Kill(cmd.Process.Pid, 0) != syscall.ESRCH {
		if time.Now().After(until) {
			t.Fatal("child not reaped")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestFinderTrashDeadline(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "osascript"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := trashWithFinder(ctx, filepath.Join(dir, "sample")); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("unbounded fallback: %v", err)
	}
}

func TestCLINegativeCacheAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ZDOTDIR", dir)
	t.Setenv("PATH", dir)
	const name = "hatch-test-absent"
	if FindCLI(name) != "" {
		t.Fatal("unexpected executable")
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho one\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if FindCLI(name) != "" {
		t.Fatal("negative cache missed")
	}
	InvalidateCLICache()
	if FindCLI(name) != path || CLIVersion(path) != "one" {
		t.Fatal("manual invalidation")
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho newer\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if CLIVersion(path) != "newer" {
		t.Fatal("stale version")
	}
}

func TestLoginShellPATHTimeout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("ZDOTDIR", dir)
	if err := os.WriteFile(filepath.Join(dir, ".zshenv"), []byte("exec /bin/sleep 30\n"), 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := LoginShellPATH()
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 8*time.Second {
		t.Fatal("unbounded login shell", time.Since(start), err)
	}
}
