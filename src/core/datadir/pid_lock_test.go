package datadir

import (
	"fmt"
	"sync"
	"testing"
)

func TestPIDLockShards(t *testing.T) {
	seen := map[*sync.Mutex]bool{}
	var counts [256]int
	var wg sync.WaitGroup
	for i := range 8192 {
		path := fmt.Sprintf("/tmp/hatch/%d.pid", i%len(counts))
		lock := PIDLock(path)
		if lock != PIDLock("/tmp/hatch/./"+fmt.Sprint(i%len(counts))+".pid") {
			t.Fatal("different clean-path locks")
		}
		seen[lock] = true
		wg.Add(1)
		go func() { defer wg.Done(); lock.Lock(); counts[i%len(counts)]++; lock.Unlock() }()
	}
	wg.Wait()
	if len(pidLocks) != 64 || len(seen) > 64 || len(seen) < 2 {
		t.Fatal(len(seen))
	}
	for _, n := range counts {
		if n != 32 {
			t.Fatal(n)
		}
	}
}
