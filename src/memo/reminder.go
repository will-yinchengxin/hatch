package memo

import (
	"sync"
	"time"
)

// ReminderScheduler owns in-process timers. The zero value is ready to use.
// Callbacks run serially with Stop and RebuildAfter and must not re-enter it.
type ReminderScheduler struct {
	mu      sync.Mutex
	timers  map[string]*time.Timer
	stopped bool
	blocked bool
}

// SuspendForRecovery reinstates the same write and timer barriers on startup
// that Restore and RestoreAfter set on an incomplete rollback.
func (s *ReminderScheduler) SuspendForRecovery(store *Store) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blocked = true
	s.clearLocked()
	store.mu.Lock()
	defer store.mu.Unlock()
	store.readOnly = ErrRecoveryRequired
}

// Schedule looks up the latest committed item, so delayed callers cannot
// replace a newer edit or arm a timer for a deleted memo.
func (s *ReminderScheduler) Schedule(store *Store, id string, onFire func(Item)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || s.blocked {
		return
	}
	s.cancelLocked(id)
	if item, ok := store.Memo(id); ok {
		s.armLocked(item, onFire)
	}
}

// Sync replaces the schedule using all pending reminders in the store.
func (s *ReminderScheduler) Sync(store *Store, onFire func(Item)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncLocked(store, onFire)
}

// RebuildAfter runs a store restore while firing is paused. A changed store
// invalidates every old timer identity before firing resumes.
func (s *ReminderScheduler) RebuildAfter(store *Store, onFire func(Item), restore func() bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if restore() {
		s.syncLocked(store, onFire)
	}
}

// RestoreAfter disarms existing timers before unlocking on a recovery failure.
func (s *ReminderScheduler) RestoreAfter(store *Store, onFire func(Item), restore func() (publish, blocked bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	publish, blocked := restore()
	if blocked {
		s.blocked = true
		s.clearLocked()
	} else if publish {
		s.blocked = false
		s.syncLocked(store, onFire)
	}
}

// Stop cancels all timers, waits for any active callback and prevents new timers.
func (s *ReminderScheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	s.clearLocked()
}

// Pending returns the number of currently armed reminders.
func (s *ReminderScheduler) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.timers)
}

func (s *ReminderScheduler) syncLocked(store *Store, onFire func(Item)) {
	s.clearLocked()
	if s.stopped || s.blocked {
		return
	}
	for _, item := range store.AllMemos() {
		s.armLocked(item, onFire)
	}
}

func (s *ReminderScheduler) armLocked(item Item, onFire func(Item)) {
	delay := time.Until(time.Unix(item.ReminderAt, 0))
	if item.ID == "" || item.Status == "done" || item.ReminderSentAt > 0 || delay <= 0 {
		return
	}
	if s.timers == nil {
		s.timers = make(map[string]*time.Timer)
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// armLocked also holds mu, so timer is assigned before it is read.
		if s.timers[item.ID] != timer {
			return
		}
		delete(s.timers, item.ID)
		onFire(item)
	})
	s.timers[item.ID] = timer
}

func (s *ReminderScheduler) cancelLocked(id string) {
	if timer := s.timers[id]; timer != nil {
		timer.Stop()
		delete(s.timers, id)
	}
}

func (s *ReminderScheduler) clearLocked() {
	for _, timer := range s.timers {
		timer.Stop()
	}
	clear(s.timers)
}
