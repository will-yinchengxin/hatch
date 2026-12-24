package memo

import (
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestReminderSchedulerFiresRestoredItemAndCancelsDeleted(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "memos.json"))
	if err != nil {
		t.Fatal(err)
	}
	var scheduler ReminderScheduler
	t.Cleanup(scheduler.Stop)
	fired := make(chan Item, 3)
	onFire := func(item Item) { fired <- item }
	due := time.Now().Unix() + 2
	for _, id := range []string{"replace", "delete"} {
		if _, err := store.SaveMemo(Item{ID: id, Title: "old", ReminderAt: due}); err != nil {
			t.Fatal(err)
		}
	}
	scheduler.Sync(store, onFire)
	if scheduler.Pending() != 2 {
		t.Fatal("expected two initial timers")
	}
	scheduler.RebuildAfter(store, onFire, func() bool {
		if _, _, err := store.DeleteMemo("delete"); err != nil {
			t.Error(err)
			return false
		}
		if _, err := store.UpdateMemo("replace", func(item *Item) error {
			item.Title = "restored"
			return nil
		}); err != nil {
			t.Error(err)
			return false
		}
		return true
	})
	// A late Schedule from the deleted item must not register another timer.
	scheduler.Schedule(store, "delete", onFire)
	if scheduler.Pending() != 1 {
		t.Fatal("rebuild kept an obsolete timer")
	}
	select {
	case item := <-fired:
		if item.ID != "replace" || item.Title != "restored" {
			t.Fatalf("obsolete timer fired: %+v", item)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("restored item did not fire")
	}
	scheduler.Stop()
	if len(fired) != 0 || scheduler.Pending() != 0 {
		t.Fatal("obsolete timer fired or remained armed")
	}
}

func TestReminderSchedulerConcurrentSyncAndStop(t *testing.T) {
	store, err := New(filepath.Join(t.TempDir(), "memos.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveMemo(Item{ID: "future", ReminderAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	var scheduler ReminderScheduler
	onFire := func(item Item) { t.Errorf("future timer fired: %+v", item) }
	scheduler.Sync(store, onFire)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, op := range []func(){scheduler.Stop, func() { scheduler.Sync(store, onFire) }, func() { scheduler.Schedule(store, "future", onFire) }} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < 30; i++ {
				op()
			}
		}()
	}
	close(start)
	wg.Wait()
	scheduler.Sync(store, onFire)
	if scheduler.Pending() != 0 {
		t.Fatal("Sync armed a timer after Stop")
	}
}
