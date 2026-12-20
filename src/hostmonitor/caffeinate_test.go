//go:build darwin && cgo

package hostmonitor

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestCaffeinateAssertions(t *testing.T) {
	var m CaffeinateManager
	t.Cleanup(func() { m.Stop() })
	var events []bool
	change := func(s CaffeinateStatus) { events = append(events, s.Active) }
	check := func(system, display bool) {
		t.Helper()
		out, err := exec.Command("/usr/bin/pmset", "-g", "assertions").Output()
		if err != nil {
			t.Fatal(err)
		}
		var owned string
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, fmt.Sprintf("pid %d(", os.Getpid())) && strings.Contains(line, "Hatch Keep Awake") {
				owned += line + "\n"
			}
		}
		if strings.Contains(owned, "PreventUserIdleSystemSleep") != system || strings.Contains(owned, "PreventUserIdleDisplaySleep") != display {
			t.Fatalf("expected system=%t display=%t, got %q", system, display, owned)
		}
	}
	first, err := m.Start(7200, true, change)
	if err != nil || !first.Active || first.ExpiresAt-first.StartedAt != 7200000 {
		t.Fatal(first, err)
	}
	check(true, true)
	for _, seconds := range []int{-1, 1, 59, 86401} {
		if s, err := m.Start(seconds, false, change); err == nil || s != first {
			t.Fatal(seconds, s, err)
		}
	}
	old := m.run
	second, err := m.Start(0, false, change)
	if err != nil || !second.Active || second.ExpiresAt != 0 {
		t.Fatal(second, err)
	}
	m.expire(old)
	check(true, false)
	m.Stop()
	m.Stop()
	check(false, false)
	if fmt.Sprint(events) != "[true true false]" {
		t.Fatal(events)
	}
}

func TestCaffeinateExpiry(t *testing.T) {
	var m CaffeinateManager
	defer m.Stop()
	done := make(chan struct{})
	_, err := m.Start(60, true, func(s CaffeinateStatus) {
		if !s.Active {
			close(done)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	m.run.timer.Reset(time.Millisecond)
	select {
	case <-done:
		if m.Status().Active {
			t.Fatal("still active")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing expiry")
	}
}
