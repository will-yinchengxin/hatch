package scanner

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestScanSkipsUnopenedFIFO(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"blocked.sh", "unknown"} {
		if err := syscall.Mkfifo(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "job"), []byte("#!/usr/bin/env python3\n# @hatch.name: Extensionless\n"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	start := time.Now()
	go func() {
		rows, err := ScanDir(dir, nil)
		done <- err == nil && len(rows) == 1 && rows[0].Language == "python" && rows[0].Name == "Extensionless"
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("unexpected scan results")
		}
		t.Log("scan duration", time.Since(start))
	case <-time.After(500 * time.Millisecond):
		t.Fatal("blocked on FIFO")
	}
}
