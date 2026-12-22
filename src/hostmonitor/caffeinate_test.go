//go:build darwin

package hostmonitor

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func sameWakeSnapshot(a, b CaffeinateStatus) bool {
	if a.Revision == 0 || b.Revision == 0 || a.Revision == b.Revision {
		return false
	}
	a.Revision = b.Revision
	return reflect.DeepEqual(a, b)
}

func TestCaffeinateAssertions(t *testing.T) {
	f := newFakeWake(t)
	m := &f.m
	var events []bool
	change := func(s CaffeinateStatus) { events = append(events, s.Active) }
	check := func(system, display bool) {
		t.Helper()
		got, held := f.current[f.next]
		if held != system || got != display || len(f.current) > 1 || (!system && len(f.current) != 0) {
			t.Fatalf("expected system=%t display=%t, got %v", system, display, f.current)
		}
	}
	first, err := m.Start(7200, true, change)
	if err != nil || !first.Active || !first.PreventDisplay || first.ExpiresAt-first.StartedAt != 7200000 {
		t.Fatal(first, err)
	}
	check(true, true)
	for _, seconds := range []int{-1, 1, 30, 59, 86401, 90000} {
		if s, err := m.Start(seconds, false, change); err == nil || !sameWakeSnapshot(s, first) {
			t.Fatal(seconds, s, err)
		}
	}
	for _, percent := range []int{4, 51} {
		if s, err := m.StartWake(WakeStartOptions{LowBatteryPercent: percent}, change); err == nil || !sameWakeSnapshot(s, first) {
			t.Fatal(s, err)
		}
	}
	old := m.run
	second, err := m.Start(0, false, change)
	if err != nil || !second.Active || second.ExpiresAt != 0 || second.LowBatteryPercent != 15 {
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
	if _, err := m.SetDisplay(true); err == nil {
		t.Fatal("display change without session")
	}
	if _, err := m.SetLidSleep(true); err == nil {
		t.Fatal("lid change without session")
	}
	if len(f.tickers) != 0 || len(f.prompts) != 0 {
		t.Fatal("unexpected guard or prompt")
	}
}

func TestCaffeinateExpiry(t *testing.T) {
	for _, lid := range []bool{false, true} {
		f := newFakeWake(t)
		m := &f.m
		done := make(chan CaffeinateStatus, 1)
		_, err := m.StartWake(WakeStartOptions{DurationSec: 60, PreventDisplay: true, PreventLidSleep: lid}, func(s CaffeinateStatus) {
			if !s.Active {
				done <- s
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		m.run.timer.Reset(time.Millisecond)
		s := waitWake(t, done)
		if s.Active || m.Status().Active || s.LastEndReason != "expired" || f.disabled || len(f.current) != 0 ||
			len(f.prompts) != 0 || s.ResidualSleepDisabled {
			t.Fatal(s)
		}
		if lid && !slices.Contains(f.commands, "/usr/bin/sudo -n /usr/bin/pmset -a disablesleep 0") {
			t.Fatal(f.commands)
		}
	}
}

func TestWakeHotSwitch(t *testing.T) {
	f := newFakeWake(t)
	m := &f.m
	first, err := m.StartWake(WakeStartOptions{DurationSec: 86400, LowBatteryGuard: true, LowBatteryPercent: 50}, nil)
	if err != nil || len(f.tickers) != 0 {
		t.Fatal(first, err)
	}
	timer := m.run.timer
	check := func(s CaffeinateStatus, err error) {
		t.Helper()
		if err != nil || !s.Active || s.StartedAt != first.StartedAt || s.ExpiresAt != first.ExpiresAt ||
			s.DurationSec != 86400 || !s.LowBatteryGuard || s.LowBatteryPercent != 50 || timer != m.run.timer {
			t.Fatal(s, err)
		}
	}
	f.now = f.now.Add(21500 * time.Millisecond)
	check(m.SetLidSleep(true))
	if len(f.holds) != 1 || !f.disabled || len(f.tickers) != 1 {
		t.Fatal(f.holds)
	}
	check(m.SetDisplay(true))
	if !slices.Equal(f.holds, []string{"acquire 86400 false", "acquire 86379 true", "release 1"}) || !m.Status().PreventLidSleep {
		t.Fatal(f.holds)
	}
	f.badAssertions = true
	if s, err := m.SetDisplay(false); err == nil || !s.PreventDisplay || len(f.current) != 1 || !f.current[2] {
		t.Fatal(s, err)
	}
	f.badAssertions = false
	check(m.SetLidSleep(false))
	waitWake(t, f.tickers[0].stopped)
	if f.disabled || len(f.holds) != 3 {
		t.Fatal(f.holds)
	}
	check(m.SetLidSleep(true))
	check(m.RestoreSystemSleep())
	waitWake(t, f.tickers[1].stopped)
	if f.disabled || m.Status().PreventLidSleep {
		t.Fatal("lid mode retained")
	}
	check(m.SetDisplay(false))
	if m.Status().PreventDisplay || len(f.current) != 1 || f.current[3] {
		t.Fatal(f.current)
	}
}

func TestWakeRollbackAndReplacement(t *testing.T) {
	f := newFakeWake(t)
	m := &f.m
	f.helper, f.cancel = false, true
	old, err := m.Start(60, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	run := m.run
	opts := WakeStartOptions{PreventLidSleep: true, LowBatteryGuard: true}
	s, err := m.StartWake(opts, nil)
	if err == nil || err.Error() != "已取消管理员授权" || !sameWakeSnapshot(old, s) || run != m.run ||
		!slices.Equal(f.holds, []string{"acquire 60 true"}) || !f.current[1] || len(f.tickers) != 0 {
		t.Fatal(s, err, f.holds)
	}
	if s, err = m.SetLidSleep(true); err == nil || !sameWakeSnapshot(old, s) {
		t.Fatal(s, err)
	}
	f.cancel = false
	old, err = m.StartWake(opts, nil)
	if err != nil || !f.disabled {
		t.Fatal(old, err)
	}
	f.cancel = true
	s, err = m.Start(0, false, nil)
	if !s.ResidualSleepDisabled || len(s.Warnings) <= len(old.Warnings) {
		t.Fatal(s)
	}
	old.ResidualSleepDisabled, old.Warnings = true, s.Warnings
	if err == nil || !sameWakeSnapshot(s, old) || !f.disabled || len(f.current) != 1 {
		t.Fatal(s, err)
	}
	f.cancel = false
	if s, err = m.Start(0, false, nil); err != nil || !s.Active || f.disabled || s.PreventLidSleep {
		t.Fatal(s, err)
	}
	waitWake(t, f.tickers[0].stopped)
}

func TestWakeRestoreFailure(t *testing.T) {
	for _, reason := range []string{"manual", "expired", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			f := newFakeWake(t)
			f.helper = false
			m := &f.m
			var last CaffeinateStatus
			_, err := m.StartWake(WakeStartOptions{DurationSec: 60, PreventLidSleep: true, LowBatteryGuard: true}, func(s CaffeinateStatus) { last = s })
			if err != nil {
				t.Fatal(err)
			}
			f.cancel = true
			switch reason {
			case "expired":
				f.now = f.now.Add(time.Minute)
				if s := m.Status(); s.LastEndReason != "expired" || !sameWakeSnapshot(s, last) {
					t.Fatal(s, last)
				}
				if !strings.Contains(waitWake(t, f.notifications), "手动恢复") {
					t.Fatal("missing reminder")
				}
			case "shutdown":
				m.Shutdown()
				m.Shutdown()
				if _, err := m.Start(0, true, nil); err == nil {
					t.Fatal("start after shutdown")
				}
				if msg := waitWake(t, f.notifications); !strings.Contains(msg, "SleepDisabled=1") {
					t.Fatal(msg)
				}
			case "manual":
				r := m.run
				timer := r.timer
				s, err := m.Stop()
				if err == nil || !strings.Contains(err.Error(), "已取消管理员授权") || !s.Active || !s.PreventLidSleep || s.LastEndReason != "" ||
					!s.ResidualSleepDisabled || !last.Active || m.run != r || r.timer != timer || len(f.current) != 1 || !f.disabled || len(f.prompts) != 2 {
					t.Fatal(s, err)
				}
				select {
				case <-f.tickers[0].stopped:
					t.Fatal("guard lost")
				default:
				}
				f.cancel = false
				if s, err = m.Stop(); err != nil || s.Active || s.LastEndReason != "manual" || f.disabled || s.ResidualSleepDisabled {
					t.Fatal(s, err)
				}
				waitWake(t, f.tickers[0].stopped)
				return
			}
			waitWake(t, f.tickers[0].stopped)
			s := m.Status()
			if s.Active || !s.ResidualSleepDisabled || !strings.Contains(strings.Join(s.Warnings, " "), "手动恢复") || len(f.current) != 0 {
				t.Fatal(s)
			}
			want := 1
			if len(f.prompts) != want || !slices.Contains(f.commands, "/usr/bin/sudo -n /usr/bin/pmset -a disablesleep 0") {
				t.Fatal(f.commands)
			}
		})
	}
}

func TestWakeLowBatteryGuard(t *testing.T) {
	for _, tc := range []struct {
		name, raw     string
		threshold     int
		end, noHelper bool
	}{
		{"at-threshold", "Now drawing from 'Battery Power'\n -InternalBattery-0 15%; discharging;", 0, true, false},
		{"below", "Now drawing from 'Battery Power'\n -InternalBattery-0 4%; discharging;", 5, true, false},
		{"no-helper", "Now drawing from 'Battery Power'\n -InternalBattery-0 0%; discharging;", 0, true, true},
		{"above", "Now drawing from 'Battery Power'\n -InternalBattery-0 16%; discharging;", 0, false, false},
		{"plugged", "Now drawing from 'AC Power'\n -InternalBattery-0 2%; charging;", 0, false, false},
		{"desktop", "Now drawing from 'AC Power'", 0, false, false},
		{"unknown-source", "-InternalBattery-0 1%; discharging;", 0, false, false},
		{"unknown-level", "Now drawing from 'Battery Power'\n -InternalBattery-0 ???", 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWake(t)
			f.battery, f.helper = tc.raw, !tc.noHelper
			m := &f.m
			ended := make(chan CaffeinateStatus, 1)
			_, err := m.StartWake(WakeStartOptions{PreventLidSleep: true, LowBatteryGuard: true, LowBatteryPercent: tc.threshold}, func(s CaffeinateStatus) {
				if !s.Active {
					ended <- s
				}
			})
			if err != nil || len(f.tickers) != 1 {
				t.Fatal(err)
			}
			tk := f.tickers[0]
			tick := func() {
				select {
				case tk.tick <- f.now:
				case <-tk.stopped:
					t.Fatal("guard stopped")
				case <-time.After(2 * time.Second):
					t.Fatal("guard blocked")
				}
			}
			tick()
			if tc.end {
				s := waitWake(t, ended)
				waitWake(t, tk.stopped)
				if s.Active || s.LastEndReason != "low_battery" || len(f.current) != 0 || f.disabled != tc.noHelper ||
					s.ResidualSleepDisabled != tc.noHelper || len(f.prompts) > 1 || waitWake(t, f.notifications) == "" {
					t.Fatal(s)
				}
			} else {
				tick() // Receiving the second tick proves the first check finished.
				if !m.Status().Active {
					t.Fatal("false low battery trigger")
				}
				if s, err := m.Stop(); err != nil || s.LastEndReason != "manual" {
					t.Fatal(s, err)
				}
				waitWake(t, tk.stopped)
				if len(f.notifications) != 0 {
					t.Fatal("spurious notification")
				}
			}
		})
	}
}

func TestWakeShutdownCancelsBlockedWork(t *testing.T) {
	for _, prompt := range []bool{true, false} {
		f := newFakeWake(t)
		f.helper = !prompt
		m := &f.m
		block := make(chan struct{})
		var guardStarted bool
		f.m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
			if path == "/usr/bin/osascript" || (guardStarted && path == pmsetPath && slices.Equal(args, []string{"-g", "batt"})) {
				close(block)
				<-ctx.Done()
				return "", ctx.Err()
			}
			return f.command(ctx, path, args...)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			m.StartWake(WakeStartOptions{PreventLidSleep: true, LowBatteryGuard: true}, nil)
			if !prompt {
				guardStarted = true // Published by the unbuffered tick.
				f.tickers[0].tick <- f.now
			}
		}()
		waitWake(t, block)
		m.Shutdown()
		waitWake(t, done)
		if !prompt {
			waitWake(t, f.tickers[0].stopped)
		}
		if f.disabled || len(f.current) != 0 {
			t.Fatal("shutdown failed")
		}
	}
}

func TestWakeReentrantCallback(t *testing.T) {
	f := newFakeWake(t)
	done := make(chan struct{})
	var events []bool
	go func() {
		defer close(done)
		f.m.Start(0, false, func(s CaffeinateStatus) {
			events = append(events, s.Active)
			if f.m.Status().Active {
				f.m.Stop()
			}
		})
	}()
	waitWake(t, done)
	if !slices.Equal(events, []bool{true, false}) {
		t.Fatal(events)
	}
}

func TestWakeConcurrentTransitions(t *testing.T) {
	f := newFakeWake(t)
	m := &f.m
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 15; j++ {
				m.StartWake(WakeStartOptions{PreventLidSleep: j%2 == 0, LowBatteryGuard: true}, func(CaffeinateStatus) { m.Status() })
				m.SetDisplay(true)
				m.SetLidSleep(j%2 != 0)
				m.Status()
				m.Stop()
			}
		}()
	}
	wg.Wait()
	if s := m.Status(); s.Active || s.ResidualSleepDisabled || len(f.current) != 0 {
		t.Fatal(s)
	}
}

func TestWakeZeroValueAndAcquisitionFailure(t *testing.T) {
	var zero CaffeinateManager
	zero.init()
	if zero.env.acquireAssertions == nil || zero.env.command == nil || zero.env.currentUser == nil ||
		zero.env.now == nil || zero.env.newTicker == nil || zero.env.notify == nil {
		t.Fatal("incomplete default environment")
	}
	zero.Shutdown() // No active session, so this performs no native operations.

	f := newFakeWake(t)
	before, err := f.m.Start(60, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.badAssertions = true
	s, err := f.m.StartWake(WakeStartOptions{PreventLidSleep: true}, nil)
	if err == nil || !sameWakeSnapshot(before, s) || f.disabled || len(f.holds) != 1 || len(f.prompts) != 0 {
		t.Fatal(s, err, f.holds)
	}
}

func TestWakeAuthorizationOutlastsDeadline(t *testing.T) {
	f := newFakeWake(t)
	f.helper = false
	f.m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
		if path == "/usr/bin/osascript" {
			f.now = f.now.Add(61 * time.Second)
		}
		return f.command(ctx, path, args...)
	}
	old, err := f.m.Start(0, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.m.StartWake(WakeStartOptions{DurationSec: 60, PreventLidSleep: true, LowBatteryGuard: true}, nil)
	if err != nil || !s.Active || s.StartedAt != old.StartedAt+61000 || s.ExpiresAt != s.StartedAt+60000 || s.ResidualSleepDisabled ||
		len(f.current) != 1 || len(f.tickers) != 1 || len(f.prompts) != 1 || !slices.Equal(f.holds, []string{"acquire 0 false", "acquire 60 false", "release 1"}) {
		t.Fatal(s, err, f.holds)
	}
}

func TestWakeStickyResidualAndVerifiedRestore(t *testing.T) {
	f := newFakeWake(t)
	f.disabled = true
	s := f.m.Status()
	if !s.ResidualSleepDisabled || s.SystemSleepDisabled == nil || !*s.SystemSleepDisabled {
		t.Fatal(s)
	}
	f.badRead = true
	if s = f.m.Status(); !s.ResidualSleepDisabled || s.SystemSleepDisabled != nil || len(s.Warnings) == 0 {
		t.Fatal(s)
	}
	if s = f.m.Diagnose().Status; !s.ResidualSleepDisabled {
		t.Fatal(s)
	}
	s, err := f.m.RestoreSystemSleep()
	if err == nil || s.LastEndReason == "restored" || !s.ResidualSleepDisabled || s.SystemSleepDisabled != nil || len(s.Warnings) == 0 {
		t.Fatal(s, err)
	}
	f.badRead = false
	f.disabled = true
	f.m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
		if path == sudoPath && slices.Equal(args, []string{"-n", pmsetPath, "-a", "disablesleep", "0"}) {
			return "", nil
		}
		return f.command(ctx, path, args...)
	}
	s, err = f.m.RestoreSystemSleep()
	if err == nil || s.LastEndReason == "restored" || !s.ResidualSleepDisabled || s.SystemSleepDisabled == nil || !*s.SystemSleepDisabled {
		t.Fatal(s, err)
	}
	f.m.env.command = f.command
	s, err = f.m.RestoreSystemSleep()
	if err != nil || s.LastEndReason != "restored" || s.ResidualSleepDisabled || s.SystemSleepDisabled == nil || *s.SystemSleepDisabled || len(s.Warnings) != 0 {
		t.Fatal(s, err)
	}
	f.badRead = true
	if f.m.Status().ResidualSleepDisabled {
		t.Fatal("confirmed recovery did not clear sticky state")
	}
}

func TestWakeStopRequiresReadback(t *testing.T) {
	f := newFakeWake(t)
	_, err := f.m.StartWake(WakeStartOptions{PreventLidSleep: true, DurationSec: 60, LowBatteryGuard: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	old := f.m.run
	f.badRead = true
	s, err := f.m.Stop()
	if err == nil || !s.Active || !s.PreventLidSleep || !s.ResidualSleepDisabled || old != f.m.run || len(f.current) != 1 || len(f.tickers) != 1 {
		t.Fatal(s, err)
	}
	select {
	case <-f.tickers[0].stopped:
		t.Fatal("guard stopped")
	default:
	}
	f.badRead = false
	s, err = f.m.Stop()
	if err != nil || s.Active || s.ResidualSleepDisabled {
		t.Fatal(s, err)
	}
	waitWake(t, f.tickers[0].stopped)
}

func TestWakeFailedAssertionCompensates(t *testing.T) {
	for _, helper := range []bool{true, false} {
		f := newFakeWake(t)
		f.helper = helper
		old, err := f.m.Start(60, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		run := f.m.run
		f.badAssertions = true
		f.commands = nil
		s, err := f.m.StartWake(WakeStartOptions{PreventLidSleep: true}, nil)
		if err == nil || !s.Active || run != f.m.run || s.StartedAt != old.StartedAt || s.ExpiresAt != old.ExpiresAt ||
			!f.current[1] || f.disabled == helper || s.ResidualSleepDisabled == helper ||
			!slices.Contains(f.commands, "/usr/bin/sudo -n "+wakeOff) || len(f.prompts) > 1 {
			t.Fatal(s, err, f.commands)
		}
		if !helper && (!strings.Contains(err.Error(), "回退失败") || len(s.Warnings) == 0) {
			t.Fatal(s, err)
		}
	}
}

func TestWakeBlockedPromptDoesNotBlockObserversOrExpiry(t *testing.T) {
	f := newFakeWake(t)
	f.helper = false
	started := make(chan struct{})
	resume := make(chan struct{})
	f.m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
		if path == "/usr/bin/osascript" {
			close(started)
			select {
			case <-resume:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			out, err := f.command(ctx, path, args...)
			f.helper = true // Compensation is available after authorization.
			return out, err
		}
		return f.command(ctx, path, args...)
	}
	if _, err := f.m.Start(60, true, nil); err != nil {
		t.Fatal(err)
	}
	old := f.m.run
	type result struct {
		s   CaffeinateStatus
		err error
	}
	done := make(chan result, 1)
	go func() { s, err := f.m.SetLidSleep(true); done <- result{s, err} }()
	waitWake(t, started)
	status := make(chan CaffeinateStatus, 1)
	go func() { status <- f.m.Status() }()
	if s := waitWake(t, status); !s.Active || s.PreventLidSleep {
		t.Fatal(s)
	}
	go func() { f.m.expire(old); status <- f.m.Status() }()
	if s := waitWake(t, status); s.Active || s.LastEndReason != "expired" || len(f.current) != 0 {
		t.Fatal(s)
	}
	close(resume)
	got := waitWake(t, done)
	if got.err == nil || got.s.Active || got.s.ResidualSleepDisabled || f.disabled || len(f.prompts) != 1 || !slices.Contains(f.commands, "/usr/bin/sudo -n "+wakeOff) {
		t.Fatal(got, f.commands)
	}
}

func TestWakeLidSwitchCrossesDeadline(t *testing.T) {
	f := newFakeWake(t)
	f.helper = false
	f.m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
		if path == "/usr/bin/osascript" {
			f.now = f.now.Add(time.Minute)
		}
		return f.command(ctx, path, args...)
	}
	if _, err := f.m.Start(60, false, nil); err != nil {
		t.Fatal(err)
	}
	s, err := f.m.SetLidSleep(true)
	if err == nil || s.Active || s.LastEndReason != "expired" || !s.ResidualSleepDisabled || len(s.Warnings) == 0 || len(f.prompts) != 1 || len(f.current) != 0 || !slices.Contains(f.commands, "/usr/bin/sudo -n "+wakeOff) {
		t.Fatal(s, err, f.commands)
	}
}

func TestWakeGuardRechecksPower(t *testing.T) {
	f := newFakeWake(t)
	var checks int
	armed := false
	f.m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
		if armed && path == pmsetPath && slices.Equal(args, []string{"-g", "batt"}) {
			checks++
			if checks == 1 {
				return "Now drawing from 'Battery Power'\n -InternalBattery-0 2%; discharging;", nil
			}
		}
		return f.command(ctx, path, args...)
	}
	if _, err := f.m.StartWake(WakeStartOptions{PreventLidSleep: true, LowBatteryGuard: true}, nil); err != nil {
		t.Fatal(err)
	}
	armed = true
	tk := f.tickers[0]
	for i := 0; i < 2; i++ {
		select {
		case tk.tick <- f.now:
		case <-tk.stopped:
			t.Fatal("terminated after reconnect")
		case <-time.After(2 * time.Second):
			t.Fatal("blocked guard")
		}
	}
	f.m.Shutdown()
	waitWake(t, tk.stopped)
	if checks != 3 || len(f.notifications) != 0 || f.disabled {
		t.Fatal(checks, len(f.notifications))
	}
}

func TestWakeRevision(t *testing.T) {
	f := newFakeWake(t)
	first := f.m.Status()
	second, err := f.m.Start(0, false, nil)
	if err != nil || first.CheckedAt != second.CheckedAt || second.Revision <= first.Revision {
		t.Fatal(first, second, err)
	}
	f.now = f.now.Add(-time.Hour)
	third := f.m.Diagnose().Status
	if third.CheckedAt >= second.CheckedAt || third.Revision <= second.Revision {
		t.Fatal(second, third)
	}
	var wg sync.WaitGroup
	revs := make(chan uint64, 64)
	for range cap(revs) {
		wg.Add(1)
		go func() { defer wg.Done(); revs <- f.m.Status().Revision }()
	}
	wg.Wait()
	close(revs)
	seen := map[uint64]bool{}
	for rev := range revs {
		if rev <= third.Revision || seen[rev] {
			t.Fatal(rev)
		}
		seen[rev] = true
	}
	final, err := f.m.Stop()
	if err != nil || final.Revision != third.Revision+65 {
		t.Fatal(final, err)
	}
}

func TestWakeTransientReadbackFailure(t *testing.T) {
	f := newFakeWake(t)
	f.disabled = true
	if !f.m.Status().ResidualSleepDisabled {
		t.Fatal("missing initial residue")
	}
	reads := 0
	f.m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
		if path == pmsetPath && slices.Equal(args, []string{"-g"}) {
			reads++
			if reads == 1 {
				return "", context.DeadlineExceeded
			}
		}
		return f.command(ctx, path, args...)
	}
	s, err := f.m.RestoreSystemSleep()
	if err == nil || s.SystemSleepDisabled != nil || s.LastEndReason == "restored" || !s.ResidualSleepDisabled || reads != 1 {
		t.Fatal(s, err, reads)
	}
	if s = f.m.Status(); s.ResidualSleepDisabled || s.SystemSleepDisabled == nil || *s.SystemSleepDisabled || reads != 2 {
		t.Fatal(s, reads)
	}
}

func TestWakeLateProbeCannotUndoRestore(t *testing.T) {
	f := newFakeWake(t)
	f.disabled = true
	entered, resume := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	f.m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
		if path == pmsetPath && slices.Equal(args, []string{"-g"}) && reads.Add(1) == 1 {
			stale, err := f.command(ctx, path, args...)
			close(entered)
			select {
			case <-resume:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			return stale, err
		}
		return f.command(ctx, path, args...)
	}
	done := make(chan CaffeinateStatus, 1)
	go func() { done <- f.m.Status() }()
	waitWake(t, entered)
	s, err := f.m.RestoreSystemSleep()
	close(resume)
	late := waitWake(t, done)
	if err != nil || late.ResidualSleepDisabled || late.SystemSleepDisabled == nil || *late.SystemSleepDisabled || late.Revision <= s.Revision || reads.Load() != 3 {
		t.Fatal(s, late, err)
	}
}

func TestWakeReplaceLidWithTimedAfterSlowRestore(t *testing.T) {
	for _, scenario := range []string{"success", "cancel", "acquire-failure", "expired-before-commit"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFakeWake(t)
			m := &f.m
			first, err := m.StartWake(WakeStartOptions{DurationSec: 7200, PreventDisplay: true, PreventLidSleep: true, LowBatteryGuard: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			old, timer, guard := m.run, m.run.timer, f.tickers[0]
			f.helper = false
			f.cancel = scenario == "cancel"
			f.badAssertions = scenario == "acquire-failure"
			var verified bool
			m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
				if path == "/usr/bin/osascript" {
					if len(f.holds) != 1 {
						t.Fatal("premature acquisition", f.holds)
					}
					f.now = f.now.Add(70 * time.Second)
				}
				out, err := f.command(ctx, path, args...)
				if path == pmsetPath && slices.Equal(args, []string{"-g"}) && !f.disabled && err == nil {
					verified = true
				}
				return out, err
			}
			acquire := m.env.acquireAssertions
			m.env.acquireAssertions = func(seconds int, display bool) (func(), error) {
				if !verified || f.disabled || seconds != 60 || display || !f.current[1] {
					t.Fatal("acquired before verified restore", seconds, display)
				}
				if scenario == "expired-before-commit" {
					f.now = f.now.Add(time.Minute)
				}
				return acquire(seconds, display)
			}
			got, err := m.StartWake(WakeStartOptions{DurationSec: 60}, nil)
			if len(f.prompts) != 1 || !got.Active {
				t.Fatal(got, err, f.prompts)
			}
			switch scenario {
			case "success":
				if err != nil || got.StartedAt != first.StartedAt+70000 || got.ExpiresAt-got.StartedAt != 60000 || got.ExpiresAt-f.now.UnixMilli() != 60000 ||
					got.PreventLidSleep || got.ResidualSleepDisabled || m.run == old || m.run.timer == nil ||
					!slices.Equal(f.holds, []string{"acquire 7200 true", "acquire 60 false", "release 1"}) {
					t.Fatal(got, err, f.holds)
				}
			case "cancel":
				if err == nil || !strings.Contains(err.Error(), "已取消管理员授权") || !got.PreventLidSleep || !f.disabled || !got.PreventDisplay ||
					m.run != old || m.run.timer != timer || got.ExpiresAt != first.ExpiresAt || len(f.holds) != 1 || !f.current[1] || old.cancelGuard == nil {
					t.Fatal(got, err, f.holds)
				}
				select {
				case <-guard.stopped:
					t.Fatal("cancel stopped original guard")
				default:
				}
				return
			default:
				if err == nil || m.run != old || old.timer != timer || got.ExpiresAt != first.ExpiresAt || got.PreventLidSleep || !got.PreventDisplay ||
					f.disabled || len(f.current) != 1 || !f.current[1] || old.cancelGuard != nil {
					t.Fatal(got, err, f.holds)
				}
			}
			waitWake(t, guard.stopped)
		})
	}
}

func startWakeShutdown(t *testing.T, m *CaffeinateManager) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() { m.Shutdown(); close(done) }()
	waitWake(t, m.env.promptContext.Done())
	return done
}

func assertWakeWaiting(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
		t.Fatal("shutdown returned while cleanup was blocked")
	case <-time.After(10 * time.Millisecond):
	}
}

func TestWakeShutdownWaitsForAutoRestore(t *testing.T) {
	for _, scenario := range []string{"complete", "retry-failure", "timeout"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFakeWake(t)
			m := &f.m
			if scenario == "timeout" {
				m.env.shutdownWait = 30 * time.Millisecond
			}
			entered, resume, expired := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var attempts atomic.Int32
			m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
				if path == sudoPath && slices.Equal(args, []string{"-n", pmsetPath, "-a", "disablesleep", "0"}) && attempts.Add(1) == 1 {
					close(entered)
					select {
					case <-resume:
					case <-ctx.Done():
						return "", ctx.Err()
					}
					if scenario == "retry-failure" {
						return "", context.DeadlineExceeded
					}
				}
				return f.command(ctx, path, args...)
			}
			if _, err := m.StartWake(WakeStartOptions{DurationSec: 60, PreventLidSleep: true}, nil); err != nil {
				t.Fatal(err)
			}
			r := m.run
			go func() { m.expire(r); close(expired) }()
			waitWake(t, entered)
			done := startWakeShutdown(t, m)
			if scenario == "timeout" {
				waitWake(t, done)
				if f.disabled || attempts.Load() != 2 {
					t.Fatal("missing bounded retry", attempts.Load())
				}
			} else {
				assertWakeWaiting(t, done)
			}
			close(resume)
			waitWake(t, expired)
			waitWake(t, done)
			want := int32(1)
			if scenario != "complete" {
				want = 2
			}
			if attempts.Load() != want || f.disabled || len(f.prompts) != 0 || len(f.notifications) != 0 || len(f.current) != 0 {
				t.Fatal(attempts.Load(), f.commands)
			}
		})
	}
}

func TestWakeShutdownWaitsForUncommittedLid(t *testing.T) {
	for _, scenario := range []string{"start", "switch", "canceled-after-write"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFakeWake(t)
			m := &f.m
			enabled, resume := make(chan struct{}), make(chan struct{})
			compensating, finish := make(chan struct{}), make(chan struct{})
			if scenario == "start" {
				acquire := m.env.acquireAssertions
				m.env.acquireAssertions = func(sec int, display bool) (func(), error) {
					close(enabled)
					<-resume
					return acquire(sec, display)
				}
			} else {
				if _, err := m.Start(0, false, nil); err != nil {
					t.Fatal(err)
				}
			}
			m.env.command = func(ctx context.Context, path string, args ...string) (string, error) {
				if path == sudoPath && slices.Equal(args, []string{"-n", pmsetPath, "-a", "disablesleep", "0"}) {
					close(compensating)
					<-finish
				}
				out, err := f.command(ctx, path, args...)
				if scenario != "start" && path == sudoPath && slices.Equal(args, []string{"-n", pmsetPath, "-a", "disablesleep", "1"}) {
					close(enabled)
					<-resume
					if scenario == "canceled-after-write" {
						return "", context.Canceled
					}
				}
				return out, err
			}
			result := make(chan error, 1)
			go func() {
				var err error
				if scenario == "start" {
					_, err = m.StartWake(WakeStartOptions{PreventLidSleep: true}, nil)
				} else {
					_, err = m.SetLidSleep(true)
				}
				result <- err
			}()
			waitWake(t, enabled)
			if !f.disabled {
				t.Fatal("system write did not precede commit")
			}
			done := startWakeShutdown(t, m)
			assertWakeWaiting(t, done)
			close(resume)
			waitWake(t, compensating)
			assertWakeWaiting(t, done)
			close(finish)
			waitWake(t, done)
			if f.disabled {
				t.Fatal("shutdown left SleepDisabled=1")
			}
			if err := waitWake(t, result); err == nil || len(f.current) != 0 || len(f.prompts) != 0 || m.Status().ResidualSleepDisabled {
				t.Fatal(err, f.commands)
			}
		})
	}
}

func TestWakeShutdownNotifiesSynchronously(t *testing.T) {
	f := newFakeWake(t)
	m := &f.m
	if _, err := m.StartWake(WakeStartOptions{PreventLidSleep: true}, nil); err != nil {
		t.Fatal(err)
	}
	f.helper = false
	started, finish := make(chan struct{}), make(chan struct{})
	var submitted atomic.Bool
	m.env.notifyExit = func(title, body string) {
		if !strings.Contains(body, "SleepDisabled=1") {
			t.Error(body)
		}
		close(started)
		<-finish
		submitted.Store(true)
	}
	done := startWakeShutdown(t, m)
	waitWake(t, started)
	assertWakeWaiting(t, done)
	close(finish)
	waitWake(t, done)
	m.Shutdown()
	if !submitted.Load() || len(f.notifications) != 0 || len(f.prompts) != 0 || !m.Status().ResidualSleepDisabled {
		t.Fatal("missing or duplicate exit notification")
	}
}

func TestWakeShutdownIgnoresExternalResidual(t *testing.T) {
	f := newFakeWake(t)
	f.disabled = true
	if !f.m.Status().ResidualSleepDisabled {
		t.Fatal("expected external residue")
	}
	f.m.Shutdown()
	if !f.disabled || slices.Contains(f.commands, "/usr/bin/sudo -n "+wakeOff) {
		t.Fatal(f.commands)
	}
}
