package hostmonitor

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestParseProcessesKeepsOnlyOwnedCommandAndToken(t *testing.T) {
	data := "  42  " + strconv.Itoa(os.Getuid()) + "  12.5  512 /Applications/My Tool.app/Contents/MacOS/Tool\n" +
		"  43  " + strconv.Itoa(os.Getuid()+1) + "  1.0  128 AnotherTool\n"
	rows := parseProcesses(data, map[int]string{42: "owned-start", 43: "other-start"})
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	own, other := rows[0], rows[1]
	if own.CPU != 12.5 || own.Memory != 512*1024 || own.StartToken != "owned-start" || own.Command != "/Applications/My Tool.app/Contents/MacOS/Tool" {
		t.Fatalf("unexpected owned process: %+v", own)
	}
	if other.StartToken != "" || other.Command != "" {
		t.Fatalf("non-owned process has additional identity data: %+v", other)
	}
}

func TestTerminateProcessRequiresMatchingStartToken(t *testing.T) {
	if os.Getuid() == 0 || os.Getuid() != os.Geteuid() {
		t.Skip("requires a normal account")
	}
	child := exec.Command("/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	t.Cleanup(func() { _ = child.Process.Kill() })
	pid := child.Process.Pid
	startToken := ownedProcessTimes()[pid]
	if startToken == "" {
		t.Fatal("owned fixture process is missing")
	}
	if err := TerminateProcess(pid, startToken+"stale"); err == nil {
		t.Fatal("stale token was accepted")
	}
	select {
	case <-done:
		t.Fatal("stale token signaled the fixture")
	default:
	}
	if err := TerminateProcess(pid, startToken); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("fixture did not exit after SIGTERM")
	}
}
