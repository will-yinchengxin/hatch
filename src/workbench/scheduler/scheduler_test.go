package scheduler

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestParseEvery(t *testing.T) {
	next, err := ParseSchedule("@every 30s")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if got := next(now); got.Sub(now) != 30*time.Second {
		t.Fatalf("expected +30s, got %v", got.Sub(now))
	}
}

func TestParseDaily(t *testing.T) {
	next, err := ParseSchedule("@daily 09:30")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 8, 0, 0, 0, time.Local)
	if got := next(now); got.Hour() != 9 || got.Minute() != 30 || got.Day() != 1 {
		t.Fatalf("expected 09:30 today, got %v", got)
	}
	now2 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.Local)
	if got := next(now2); got.Day() != 2 || got.Hour() != 9 || got.Minute() != 30 {
		t.Fatalf("expected 09:30 next day, got %v", got)
	}
}

func TestParseHourly(t *testing.T) {
	next, err := ParseSchedule("@hourly :15")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.Local)
	if got := next(now); got.Hour() != 10 || got.Minute() != 15 {
		t.Fatalf("expected 10:15, got %v", got)
	}
	now2 := time.Date(2026, 1, 1, 10, 20, 0, 0, time.Local)
	if got := next(now2); got.Hour() != 11 || got.Minute() != 15 {
		t.Fatalf("expected 11:15, got %v", got)
	}
}

func TestParseErrors(t *testing.T) {
	for _, s := range []string{"", "@every", "@every 100ms", "@daily 25:00", "@hourly :99", "garbage"} {
		if _, err := ParseSchedule(s); err == nil {
			t.Errorf("%q should have errored", s)
		}
	}
}

func TestScheduleRuns(t *testing.T) {
	s := New()
	defer s.Remove("t")
	ch := make(chan struct{}, 1)
	if err := s.Schedule("t", "@every 1s", func() { ch <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("job did not fire within 3s")
	}
}

func TestActualDeadlineAndOverlapBudget(t *testing.T) {
	s := NewWithLimit(2)
	defer s.Stop()
	var calls atomic.Int32
	hold := make(chan struct{})
	defer close(hold)
	entered := make(chan struct{}, 2)
	run := func() { calls.Add(1); entered <- struct{}{}; <-hold }
	if err := s.Schedule("one", "@every 1s", run); err != nil {
		t.Fatal(err)
	}
	when, _ := s.NextRun("one")
	if again, _ := s.NextRun("one"); !again.Equal(when) {
		t.Fatal("deadline drift")
	}
	select {
	case <-entered:
	case <-time.After(4 * time.Second):
		t.Fatal("job not started")
	}
	// Let one deadline overlap while a second slot is still free.
	time.Sleep(1200 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatal("same script overlapped")
	}
	for _, id := range []string{"two", "three"} {
		if err := s.Schedule(id, "@every 1s", run); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(1200 * time.Millisecond)
	if next, _ := s.NextRun("one"); !next.After(when.Add(time.Second)) || calls.Load() != 2 {
		t.Fatalf("budget violated %d %v", calls.Load(), next)
	}
}

func TestDailyPendingCoalescesAndCancels(t *testing.T) {
	for _, stop := range []bool{false, true} {
		s := NewWithLimit(1)
		entered := make(chan struct{})
		release := make(chan struct{})
		fired := make(chan string, 3)
		for _, id := range []string{"active", "removed", "daily"} {
			if err := s.Schedule(id, "@every 24h", func() {
				if id == "active" {
					close(entered)
					<-release
				}
				fired <- id
			}); err != nil {
				t.Fatal(err)
			}
		}
		s.mu.Lock()
		s.due("active")
		s.due("removed")
		s.due("daily")
		s.due("daily")
		s.due("active")
		n := len(s.pending)
		s.mu.Unlock()
		<-entered
		s.Remove("removed")
		if stop {
			s.Stop()
		}
		close(release)
		if n != 2 || <-fired != "active" {
			t.Fatal("pending count", n)
		}
		if !stop {
			select {
			case id := <-fired:
				if id != "daily" {
					t.Fatal(id)
				}
			case <-time.After(time.Second):
				t.Fatal("lost daily trigger")
			}
		}
		deadline := time.Now().Add(time.Second)
		for {
			s.mu.Lock()
			idle := len(s.active) == 0 && len(s.pending) == 0
			s.mu.Unlock()
			if idle {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("did not drain")
			}
			time.Sleep(time.Millisecond)
		}
		if len(fired) != 0 {
			t.Fatal("duplicate or cancelled job fired")
		}
		s.Stop()
	}
}
