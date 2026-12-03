package hostmonitor

import (
	"os/exec"
	"slices"
	"testing"
	"time"
)

func TestCaffeinateArguments(t *testing.T) {
	for _, duration := range []int{-1, 1, 59, 86401} {
		if _, err := caffeinateArgs(duration, false, 42); err == nil {
			t.Errorf("accepted duration %d", duration)
		}
	}
	args, err := caffeinateArgs(60, true, 42)
	if err != nil || !slices.Equal(args, []string{"-i", "-w", "42", "-d", "-t", "60"}) {
		t.Fatalf("arguments = %v, %v", args, err)
	}
}

func TestCaffeinateReplaceStopAndNaturalExit(t *testing.T) {
	manager := &CaffeinateManager{}
	t.Cleanup(func() { manager.Stop() })
	events := make(chan CaffeinateStatus, 10)
	onChange := func(status CaffeinateStatus) { events <- status }
	start := func(cmd *exec.Cmd) CaffeinateStatus {
		t.Helper()
		status, err := manager.start(cmd, 60, false, onChange)
		if err != nil || !status.Active {
			t.Fatalf("start = %+v, %v", status, err)
		}
		return status
	}
	first := exec.Command("/bin/sleep", "10")
	start(first)
	second := exec.Command("/bin/sleep", "10")
	start(second)
	if first.ProcessState == nil || !manager.Status().Active {
		t.Fatal("replacement did not reap the first process")
	}
	if status := manager.Stop(); status.Active || second.ProcessState == nil {
		t.Fatal("stop did not reap the second process")
	}
	for _, active := range []bool{true, true, false} {
		if status := <-events; status.Active != active {
			t.Fatalf("event = %+v, active want %v", status, active)
		}
	}
	start(exec.Command("/usr/bin/true"))
	<-events
	select {
	case status := <-events:
		if status.Active || manager.Status().Active {
			t.Fatal("exited process still active")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing exit notification")
	}
}
