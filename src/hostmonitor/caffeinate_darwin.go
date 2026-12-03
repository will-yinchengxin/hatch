package hostmonitor

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
)

type CaffeinateStatus struct {
	Active         bool  `json:"active"`
	PreventDisplay bool  `json:"preventDisplay"`
	DurationSec    int   `json:"durationSec"`
	StartedAt      int64 `json:"startedAt,omitempty"`
	ExpiresAt      int64 `json:"expiresAt,omitempty"`
}

type caffeinateRun struct {
	cmd      *exec.Cmd
	done     chan struct{}
	timer    *time.Timer
	status   CaffeinateStatus
	onChange func(CaffeinateStatus)
}

type CaffeinateManager struct {
	mu  sync.Mutex
	run *caffeinateRun
}

func caffeinateArgs(durationSec int, preventDisplay bool, pid int) ([]string, error) {
	if durationSec != 0 && (durationSec < 60 || durationSec > 86400) {
		return nil, fmt.Errorf("防休眠时长须为持续或 60–86400 秒")
	}
	args := []string{"-i", "-w", strconv.Itoa(pid)}
	if preventDisplay {
		args = append(args, "-d")
	}
	if durationSec > 0 {
		args = append(args, "-t", strconv.Itoa(durationSec))
	}
	return args, nil
}

// onChange is called in transition order and must not call back into the manager.
func (m *CaffeinateManager) Start(durationSec int, preventDisplay bool, onChange func(CaffeinateStatus)) (CaffeinateStatus, error) {
	args, err := caffeinateArgs(durationSec, preventDisplay, os.Getpid())
	if err != nil {
		return m.Status(), err
	}
	return m.start(exec.Command("/usr/bin/caffeinate", args...), durationSec, preventDisplay, onChange)
}

func (m *CaffeinateManager) start(cmd *exec.Cmd, durationSec int, preventDisplay bool, onChange func(CaffeinateStatus)) (CaffeinateStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	previous := m.run
	if previous != nil {
		m.stopLocked(previous)
	}
	if err := cmd.Start(); err != nil {
		if previous != nil {
			previous.emit(CaffeinateStatus{})
		}
		return CaffeinateStatus{}, fmt.Errorf("启动防休眠失败: %w", err)
	}

	now := time.Now()
	run := &caffeinateRun{
		cmd: cmd, done: make(chan struct{}), onChange: onChange,
		status: CaffeinateStatus{Active: true, PreventDisplay: preventDisplay, DurationSec: durationSec, StartedAt: now.UnixMilli()},
	}
	m.run = run
	if durationSec > 0 {
		duration := time.Duration(durationSec) * time.Second
		run.status.ExpiresAt = now.Add(duration).UnixMilli()
		// -t drops the assertion. Independently reap the PID watcher at expiry.
		run.timer = time.AfterFunc(duration, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.run == run {
				m.stopLocked(run)
				run.emit(CaffeinateStatus{})
			}
		})
	}
	go func() {
		_ = cmd.Wait()
		close(run.done)
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.run == run {
			m.clearLocked(run)
			run.emit(CaffeinateStatus{})
		}
	}()
	run.emit(run.status)
	return run.status, nil
}

func (m *CaffeinateManager) Status() CaffeinateStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run != nil {
		return m.run.status
	}
	return CaffeinateStatus{}
}

func (m *CaffeinateManager) Stop() CaffeinateStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if run := m.run; run != nil {
		m.stopLocked(run)
		run.emit(CaffeinateStatus{})
	}
	return CaffeinateStatus{}
}

func (m *CaffeinateManager) stopLocked(run *caffeinateRun) {
	m.clearLocked(run)
	_ = run.cmd.Process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-run.done:
	case <-timer.C:
		_ = run.cmd.Process.Kill()
		<-run.done
	}
}

func (m *CaffeinateManager) clearLocked(run *caffeinateRun) {
	m.run = nil
	if run.timer != nil {
		run.timer.Stop()
	}
}

func (run *caffeinateRun) emit(status CaffeinateStatus) {
	if run.onChange != nil {
		run.onChange(status)
	}
}
