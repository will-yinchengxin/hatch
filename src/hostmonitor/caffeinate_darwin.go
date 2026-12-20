package hostmonitor

import (
	"fmt"
	"sync"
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
	release  func()
	timer    *time.Timer
	status   CaffeinateStatus
	onChange func(CaffeinateStatus)
}

type CaffeinateManager struct {
	mu  sync.Mutex
	run *caffeinateRun
}

// Callbacks run in transition order under mu and must not reenter the manager.
func (m *CaffeinateManager) Start(seconds int, display bool, change func(CaffeinateStatus)) (CaffeinateStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if seconds != 0 && (seconds < 60 || seconds > 86400) {
		return m.statusLocked(), fmt.Errorf("防休眠时长须为持续或 60–86400 秒")
	}
	// Acquire both before replacing an existing session, so failure leaves it intact.
	now := time.Now()
	release, err := acquireSleepAssertions(seconds, display)
	if err != nil {
		return m.statusLocked(), err
	}
	m.clearLocked()
	run := &caffeinateRun{release: release, onChange: change, status: CaffeinateStatus{Active: true, PreventDisplay: display, DurationSec: seconds, StartedAt: now.UnixMilli()}}
	m.run = run
	if seconds > 0 {
		deadline := now.Add(time.Duration(seconds) * time.Second)
		run.status.ExpiresAt = deadline.UnixMilli()
		run.timer = time.AfterFunc(time.Until(deadline), func() { m.expire(run) })
	}
	if change != nil {
		change(run.status)
	}
	return run.status, nil
}

func (m *CaffeinateManager) expire(run *caffeinateRun) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run == run {
		m.stopLocked()
	}
}

func (m *CaffeinateManager) Status() CaffeinateStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if run := m.run; run != nil && run.status.ExpiresAt != 0 && time.Now().UnixMilli() >= run.status.ExpiresAt {
		// A native timeout may have elapsed while the Go process was suspended.
		m.stopLocked()
	}
	return m.statusLocked()
}

func (m *CaffeinateManager) statusLocked() CaffeinateStatus {
	if m.run != nil {
		return m.run.status
	}
	return CaffeinateStatus{}
}

func (m *CaffeinateManager) Stop() CaffeinateStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopLocked()
	return CaffeinateStatus{}
}

func (m *CaffeinateManager) stopLocked() {
	run := m.run
	m.clearLocked()
	if run != nil && run.onChange != nil {
		run.onChange(CaffeinateStatus{})
	}
}

func (m *CaffeinateManager) clearLocked() {
	if run := m.run; run != nil {
		if run.timer != nil {
			run.timer.Stop()
		}
		run.release()
		m.run = nil
	}
}
