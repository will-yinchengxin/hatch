package hostmonitor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

type WakeStartOptions struct {
	DurationSec       int  `json:"durationSec"`
	PreventDisplay    bool `json:"preventDisplay"`
	PreventLidSleep   bool `json:"preventLidSleep"`
	LowBatteryGuard   bool `json:"lowBatteryGuard"`
	LowBatteryPercent int  `json:"lowBatteryPercent"`
}

type CaffeinateStatus struct {
	Revision              uint64   `json:"revision"`
	Active                bool     `json:"active"`
	PreventDisplay        bool     `json:"preventDisplay"`
	PreventLidSleep       bool     `json:"preventLidSleep"`
	DurationSec           int      `json:"durationSec"`
	StartedAt             int64    `json:"startedAt,omitempty"`
	ExpiresAt             int64    `json:"expiresAt,omitempty"`
	LowBatteryGuard       bool     `json:"lowBatteryGuard"`
	LowBatteryPercent     int      `json:"lowBatteryPercent"`
	SystemSleepDisabled   *bool    `json:"systemSleepDisabled,omitempty"`
	ResidualSleepDisabled bool     `json:"residualSleepDisabled"`
	HelperInstalled       bool     `json:"helperInstalled"`
	LidClosed             *bool    `json:"lidClosed,omitempty"`
	OnACPower             *bool    `json:"onACPower,omitempty"`
	BatteryPercent        *int     `json:"batteryPercent,omitempty"`
	LastEndReason         string   `json:"lastEndReason,omitempty"`
	Warnings              []string `json:"warnings,omitempty"`
	CheckedAt             int64    `json:"checkedAt"`
}

type caffeinateRun struct {
	release     func()
	timer       *time.Timer
	cancelGuard context.CancelFunc
	status      CaffeinateStatus
	onChange    func(CaffeinateStatus)
}

type CaffeinateManager struct {
	once          sync.Once
	shutdownOnce  sync.Once
	env           wakeEnv
	cancelPrompts context.CancelFunc

	ctrlMu  sync.Mutex // user operations only, never taken by timers or observers
	stateMu sync.Mutex // memory only
	run     *caffeinateRun
	closed  bool
	// ctrlMu allows only one explicit lid transition. Track it from before
	// authorization through commit/compensation, independently of autoEnd.
	lidOp          chan struct{}
	enabling       bool
	lidOwned       bool          // Only undo a change made by Hatch, never a status probe.
	restoring      chan struct{} // a detached run must finish its silent restore before a new start
	lastEndReason  string
	residual       bool
	restoreWarning string
	revision       uint64
	generation     uint64
	pending        []func()
	dispatching    bool
}

func (m *CaffeinateManager) init() {
	m.once.Do(func() {
		if m.env.command == nil {
			m.env = localWakeEnv()
		}
		m.env.helper = &sampleCache[bool]{}
		if m.env.shutdownWait <= 0 {
			m.env.shutdownWait = 3 * time.Second
		}
		m.env.promptContext, m.cancelPrompts = context.WithCancel(context.Background())
	})
}

func (m *CaffeinateManager) snapshot() CaffeinateStatus { return m.observe(nil) }

// Never publish probes from before a state transition. An explicit restore
// commits against the exact same pmset sample returned to the caller.
// applyLocked may only update memory, never perform I/O or deliver events.
func (m *CaffeinateManager) observe(applyLocked func(*bool)) CaffeinateStatus {
	m.init()
	for {
		m.stateMu.Lock()
		gen := m.generation
		m.stateMu.Unlock()
		var probes CaffeinateStatus
		m.env.inspect(&probes)
		flag := m.env.sleepDisabled()
		m.stateMu.Lock()
		if gen != m.generation {
			m.stateMu.Unlock()
			continue
		}
		if applyLocked != nil {
			applyLocked(flag)
		}
		s := CaffeinateStatus{LowBatteryPercent: 15, LastEndReason: m.lastEndReason}
		if m.run != nil {
			s = m.run.status
		}
		s.SystemSleepDisabled = flag
		s.HelperInstalled, s.LidClosed = probes.HelperInstalled, probes.LidClosed
		s.OnACPower, s.BatteryPercent = probes.OnACPower, probes.BatteryPercent
		s.CheckedAt = probes.CheckedAt
		if flag != nil {
			if !*flag {
				if m.residual {
					m.generation++
				}
				if !s.PreventLidSleep && m.lidOp == nil {
					m.lidOwned = false
				}
				m.residual, m.restoreWarning = false, ""
			} else if !s.PreventLidSleep && !m.residual {
				m.residual = true
				m.generation++
			}
		}
		s.ResidualSleepDisabled = m.residual
		warning := m.restoreWarning
		m.revision++
		s.Revision = m.revision
		m.stateMu.Unlock()
		wakeWarnings(&s, warning)
		return s
	}
}

func (m *CaffeinateManager) emit(r *caffeinateRun, s CaffeinateStatus) {
	if r == nil || r.onChange == nil {
		return
	}
	m.stateMu.Lock()
	m.pending = append(m.pending, func() { r.onChange(s) })
	if m.dispatching {
		m.stateMu.Unlock()
		return
	}
	m.dispatching = true
	for len(m.pending) > 0 {
		fn := m.pending[0]
		m.pending[0] = nil
		m.pending = m.pending[1:]
		m.stateMu.Unlock()
		fn()
		m.stateMu.Lock()
	}
	m.dispatching = false
	m.stateMu.Unlock()
}

var (
	errWakeClosed = errors.New("Hatch 正在退出")
	errNoWake     = errors.New("当前没有运行中的防休眠会话")
	errWakeEnded  = errors.New("防休眠会话已到期或已结束，未应用更改")
)

func (r *caffeinateRun) due(now time.Time) bool {
	return r != nil && r.status.ExpiresAt != 0 && now.UnixMilli() >= r.status.ExpiresAt
}

func (m *CaffeinateManager) expireDue() {
	now := m.env.now()
	m.stateMu.Lock()
	r := m.run
	due := r.due(now)
	m.stateMu.Unlock()
	if due {
		m.expire(r)
	}
}

func (m *CaffeinateManager) Status() CaffeinateStatus {
	m.init()
	m.expireDue()
	return m.snapshot()
}

func (m *CaffeinateManager) Diagnose() WakeDebugReport {
	s := m.snapshot() // Read-only, even if the timer is overdue.
	return m.env.diagnose(s)
}

// Only explicit controls wait for other controls. A detached run may still
// be restoring sleep; never let its trailing "0" undo a new "1".
func (m *CaffeinateManager) beginControl() (*caffeinateRun, error) {
	m.init()
	m.expireDue()
	m.ctrlMu.Lock()
	m.stateMu.Lock()
	r, done, closed := m.run, m.restoring, m.closed
	m.stateMu.Unlock()
	if done != nil {
		<-done
	}
	if closed || m.env.promptContext.Err() != nil {
		m.ctrlMu.Unlock()
		return nil, errWakeClosed
	}
	return r, nil
}

func (m *CaffeinateManager) control(op func(*caffeinateRun) (*caffeinateRun, error)) (CaffeinateStatus, error) {
	r, err := m.beginControl()
	if err != nil {
		return m.snapshot(), err
	}
	change, err := op(r)
	m.env.helper.invalidate()
	s := m.snapshot()
	m.ctrlMu.Unlock()
	// A callback may itself start or stop a session.
	if s.ExpiresAt != 0 && s.CheckedAt >= s.ExpiresAt {
		s = m.Status()
	}

	m.emit(change, s)
	return s, err
}

func (r *caffeinateRun) releaseAll() {
	if r.timer != nil {
		r.timer.Stop()
	}
	if r.cancelGuard != nil {
		r.cancelGuard()
	}
	r.release()
}

func (m *CaffeinateManager) beginLidOp(enabling bool) error {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	if m.closed {
		return errWakeClosed
	}
	m.lidOp = make(chan struct{})
	m.enabling = enabling
	return nil
}

func (m *CaffeinateManager) finishLidOp() {
	m.stateMu.Lock()
	close(m.lidOp)
	m.lidOp = nil
	m.enabling = false
	m.stateMu.Unlock()
}

func (m *CaffeinateManager) enableLid() error {
	err := m.env.setSystemSleepDisabled(true, true)
	m.stateMu.Lock()
	if err == nil {
		m.lidOwned = true
		m.enabling = false
	}
	closed := m.closed
	m.stateMu.Unlock()
	if !closed {
		return err
	}
	// Killing the authorization UI can race with a successful system write.
	// Keep the transition registered until we can prove sleep is enabled.
	if err != nil {
		if flag := m.env.sleepDisabled(); flag != nil && !*flag {
			return err
		}
		m.stateMu.Lock()
		m.lidOwned = true
		m.stateMu.Unlock()
	} else {
		err = errWakeClosed
	}
	return m.compensate(err)
}

func (m *CaffeinateManager) recordRestoreLocked(flag *bool, err error) error {
	if err == nil && (flag == nil || *flag) {
		err = errors.New("未确认 SleepDisabled=0，请手动恢复系统休眠")
	}
	m.generation++
	if flag != nil && !*flag {
		m.lidOwned = false
		m.residual, m.restoreWarning = false, ""
	} else {
		m.residual = true
		m.restoreWarning = fmt.Sprintf("系统休眠恢复未确认，请手动恢复：%v", err)
	}
	return err
}

func (m *CaffeinateManager) restore(prompt bool) error {
	err := m.env.setSystemSleepDisabled(false, prompt)
	flag := m.env.sleepDisabled()
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.recordRestoreLocked(flag, err)
}

func (m *CaffeinateManager) compensate(cause error) error {
	if err := m.restore(false); err != nil {
		if m.env.promptContext.Err() == nil {
			m.env.notify("Hatch 防休眠", "合盖设置回退失败，请手动恢复系统休眠。")
		}
		return errors.Join(cause, fmt.Errorf("合盖设置回退失败：%w", err))
	}
	return cause
}

func (m *CaffeinateManager) Start(seconds int, display bool, change func(CaffeinateStatus)) (CaffeinateStatus, error) {
	return m.StartWake(WakeStartOptions{DurationSec: seconds, PreventDisplay: display}, change)
}

func (m *CaffeinateManager) StartWake(opts WakeStartOptions, change func(CaffeinateStatus)) (CaffeinateStatus, error) {
	return m.control(func(old *caffeinateRun) (*caffeinateRun, error) {
		if opts.DurationSec != 0 && (opts.DurationSec < 60 || opts.DurationSec > 86400) {
			return nil, errors.New("防休眠时长须为持续或 60–86400 秒")
		}
		if opts.LowBatteryPercent == 0 {
			opts.LowBatteryPercent = 15
		}
		if opts.LowBatteryPercent < 5 || opts.LowBatteryPercent > 50 {
			return nil, errors.New("低电量阈值须为 5–50%")
		}

		held := old != nil && old.status.PreventLidSleep
		enable := opts.PreventLidSleep && !held
		disable := held && !opts.PreventLidSleep
		if enable || disable {
			if err := m.beginLidOp(enable); err != nil {
				return nil, err
			}
			defer m.finishLidOp()
		}
		if enable {
			if err := m.enableLid(); err != nil {
				return nil, err
			}
		} else if disable {
			if err := m.restore(true); err != nil {
				return nil, err
			}
			// The old idle assertions remain valid if acquisition fails, but
			// the verified system restore has already ended its lid protection.
			m.stateMu.Lock()
			if m.closed || m.run != old {
				m.stateMu.Unlock()
				return nil, errWakeEnded
			}
			m.setLidLocked(old, false)
			m.stateMu.Unlock()
		}
		// A new lease starts after authorization. An existing lid lease is
		// transferred on commit and must never be rolled back on failure.
		now := m.env.now()
		release, err := m.env.acquireAssertions(opts.DurationSec, opts.PreventDisplay)
		if err != nil {
			if enable {
				err = m.compensate(err)
			}
			if disable {
				return old, err
			}
			return nil, err
		}
		r := &caffeinateRun{release: release, onChange: change, status: CaffeinateStatus{
			Active: true, StartedAt: now.UnixMilli(), DurationSec: opts.DurationSec,
			PreventDisplay: opts.PreventDisplay, PreventLidSleep: opts.PreventLidSleep,
			LowBatteryGuard: opts.LowBatteryGuard, LowBatteryPercent: opts.LowBatteryPercent,
		}}
		if opts.DurationSec > 0 {
			r.status.ExpiresAt = now.Add(time.Duration(opts.DurationSec) * time.Second).UnixMilli()
		}
		at := m.env.now()
		m.stateMu.Lock()
		if m.closed || r.due(at) || (held && m.run != old) {
			m.stateMu.Unlock()
			release()
			err = errWakeEnded
			if enable {
				err = m.compensate(err)
			}
			if disable {
				return old, err
			}
			return nil, err
		}
		replaced := m.run
		m.run, m.lastEndReason = r, ""
		m.generation++
		if opts.DurationSec > 0 {
			r.timer = time.AfterFunc(time.Duration(r.status.ExpiresAt-at.UnixMilli())*time.Millisecond, func() { m.expire(r) })
		}
		m.stateMu.Unlock()
		if replaced != nil {
			replaced.releaseAll()
		}
		m.startGuard(r)
		return r, nil
	})
}

func (m *CaffeinateManager) expire(r *caffeinateRun) { m.autoEnd(r, nil, "expired") }

// Detach once. The caller that wins owns all cleanup; no external calls
// (including assertion release) run under stateMu.
func (m *CaffeinateManager) autoEnd(r *caffeinateRun, guard context.Context, reason string) {
	now := m.env.now()
	m.stateMu.Lock()
	if r == nil || m.run != r || (guard != nil && guard.Err() != nil) {
		m.stateMu.Unlock()
		return
	}
	if r.due(now) {
		reason = "expired"
	}
	m.run, m.lastEndReason = nil, reason
	m.generation++
	if r.status.PreventLidSleep {
		m.restoring = make(chan struct{})
		m.residual = true
	}
	m.stateMu.Unlock()
	r.releaseAll()
	var err error
	if r.status.PreventLidSleep {
		err = m.restore(false)
		m.stateMu.Lock()
		close(m.restoring)
		m.restoring = nil
		m.stateMu.Unlock()
	}
	if m.env.promptContext.Err() != nil {
		return
	}
	if err != nil {
		m.env.notify("Hatch 防休眠", "系统可能仍处于 SleepDisabled=1，请手动恢复系统休眠或重启 Mac。")
	} else if reason == "low_battery" {
		m.env.notify("Hatch 防休眠", "电量已达保护阈值，已结束防休眠会话。")
	}
	if m.env.promptContext.Err() == nil {
		m.emit(r, m.snapshot())
	}
}

func (m *CaffeinateManager) Shutdown() {
	m.init()
	m.shutdownOnce.Do(func() {
		m.stateMu.Lock()
		m.closed = true
		r, op, restore := m.run, m.lidOp, m.restoring
		if r != nil {
			m.run, m.lastEndReason = nil, "manual"
			m.generation++
		}
		m.stateMu.Unlock()
		m.cancelPrompts()
		if r != nil {
			r.releaseAll()
		}

		// No new operations can register after closed. Both channels share
		// one deadline; completing a rollback never needs to take ctrlMu here.
		ctx, cancel := context.WithTimeout(context.Background(), m.env.shutdownWait)
		defer cancel()
		for _, done := range []chan struct{}{op, restore} {
			if done != nil {
				select {
				case <-done:
				case <-ctx.Done():
				}
			}
		}
		m.stateMu.Lock()
		owned, enabling := m.lidOwned, m.enabling
		m.stateMu.Unlock()
		if !owned && !enabling {
			return
		}
		if err := m.restore(false); err != nil {
			notify := m.env.notifyExit
			if notify == nil {
				notify = m.env.notify
			}
			notify("Hatch 防休眠", "系统可能仍处于 SleepDisabled=1，请手动恢复系统休眠或重启 Mac。")
		}
	})
}

func (m *CaffeinateManager) Stop() (CaffeinateStatus, error) {
	return m.control(func(r *caffeinateRun) (*caffeinateRun, error) {
		if r == nil {
			return nil, nil
		}
		if r.status.PreventLidSleep {
			if err := m.beginLidOp(false); err != nil {
				return nil, err
			}
			defer m.finishLidOp()
			if err := m.restore(true); err != nil {
				return nil, err
			}
		}
		m.stateMu.Lock()
		if m.run != r {
			m.stateMu.Unlock()
			return nil, errWakeEnded
		}
		m.run, m.lastEndReason = nil, "manual"
		m.generation++
		m.stateMu.Unlock()
		r.releaseAll()
		return r, nil
	})
}

func (m *CaffeinateManager) SetDisplay(prevent bool) (CaffeinateStatus, error) {
	return m.control(func(r *caffeinateRun) (*caffeinateRun, error) {
		if r == nil {
			return nil, errNoWake
		}
		if r.status.PreventDisplay == prevent {
			return nil, nil
		}
		seconds := 0
		if r.status.ExpiresAt != 0 {
			seconds = max(1, int((r.status.ExpiresAt-m.env.now().UnixMilli()+999)/1000))
		}
		release, err := m.env.acquireAssertions(seconds, prevent)
		if err != nil {
			return nil, err
		}
		now := m.env.now()
		m.stateMu.Lock()
		if m.closed || m.run != r || r.due(now) {
			m.stateMu.Unlock()
			release()
			return nil, errWakeEnded
		}
		old := r.release
		r.release = release
		r.status.PreventDisplay = prevent
		m.generation++
		m.stateMu.Unlock()
		old()
		return r, nil
	})
}

func (m *CaffeinateManager) SetLidSleep(prevent bool) (CaffeinateStatus, error) {
	return m.control(func(r *caffeinateRun) (*caffeinateRun, error) {
		if r == nil {
			return nil, errNoWake
		}
		if r.status.PreventLidSleep == prevent {
			return nil, nil
		}
		if err := m.beginLidOp(prevent); err != nil {
			return nil, err
		}
		defer m.finishLidOp()
		if prevent {
			if err := m.enableLid(); err != nil {
				return nil, err
			}
		} else if err := m.restore(true); err != nil {
			return nil, err
		}
		now := m.env.now()
		m.stateMu.Lock()
		if m.closed || m.run != r || r.due(now) {
			m.stateMu.Unlock()
			if prevent {
				return nil, m.compensate(errWakeEnded)
			}
			return nil, errWakeEnded
		}
		m.setLidLocked(r, prevent)
		m.stateMu.Unlock()
		if prevent {
			m.startGuard(r)
		}
		return r, nil
	})
}

func (m *CaffeinateManager) setLidLocked(r *caffeinateRun, prevent bool) {
	if r.cancelGuard != nil {
		r.cancelGuard()
		r.cancelGuard = nil
	}
	r.status.PreventLidSleep = prevent
	m.generation++
}

func (m *CaffeinateManager) startGuard(r *caffeinateRun) {
	if !r.status.PreventLidSleep || !r.status.LowBatteryGuard {
		return
	}
	ticks, stop := m.env.newTicker(30 * time.Second)
	m.stateMu.Lock()
	if m.run != r || m.closed {
		m.stateMu.Unlock()
		stop()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancelGuard = cancel
	threshold := r.status.LowBatteryPercent
	m.stateMu.Unlock()
	low := func() bool {
		ac, n := m.env.power(ctx)
		return ac != nil && !*ac && n != nil && *n <= threshold
	}
	go func() {
		defer stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
				if low() && ctx.Err() == nil && low() {
					m.autoEnd(r, ctx, "low_battery")
					return
				}
			}
		}
	}()
}

// Uninstall can fail after pmset succeeds. Always reconcile the live flag
// before deciding whether to keep the guard and lid lease.
func (m *CaffeinateManager) restoreSystem(uninstall bool) (CaffeinateStatus, error) {
	_, err := m.beginControl()
	if err != nil {
		return m.snapshot(), err
	}
	defer m.ctrlMu.Unlock()
	if err := m.beginLidOp(false); err != nil {
		return m.snapshot(), err
	}
	defer m.finishLidOp()
	if uninstall {
		err = m.env.uninstallHelper()
	} else {
		err = m.env.setSystemSleepDisabled(false, true)
	}
	s := m.observe(func(flag *bool) {
		err = m.recordRestoreLocked(flag, err)
		if flag == nil || *flag || (err != nil && !uninstall) {
			return
		}
		if r := m.run; r != nil {
			m.setLidLocked(r, false)
			r.status.LastEndReason = "restored"
		}
		m.lastEndReason = "restored"
	})
	if uninstall && err == nil && s.HelperInstalled {
		err = errors.New("卸载后仍检测到免密权限，请检查系统设置")
	}
	return s, err
}

func (m *CaffeinateManager) RestoreSystemSleep() (CaffeinateStatus, error) {
	return m.restoreSystem(false)
}

func (m *CaffeinateManager) InstallLidSleepHelper() (CaffeinateStatus, error) {
	return m.control(func(*caffeinateRun) (*caffeinateRun, error) { return nil, m.env.installHelper() })
}

func (m *CaffeinateManager) UninstallLidSleepHelper() (CaffeinateStatus, error) {
	return m.restoreSystem(true)
}
