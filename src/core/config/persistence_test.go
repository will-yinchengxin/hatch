package config

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
)

func TestConcurrentSnapshotsKeepNewestAndDiskModules(t *testing.T) {
	path := writeConfigFile(t, `{}`)
	cfg := Default()
	cfg.Directories = []Directory{{Path: "original"}}
	var snapshots []Snapshot
	for i := 0; i < 20; i++ {
		cfg.Directories[0].Path = fmt.Sprintf("directory-%d", i)
		snapshot, err := cfg.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		snapshots = append(snapshots, snapshot)
	}
	cfg.Directories[0].Path = "mutated after capture"
	if err := os.WriteFile(path, []byte(`{"modules":{"memo":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, snapshot := range snapshots {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			modules, err := SaveSnapshot(snapshot)
			if errors.Is(err, ErrSupersededSnapshot) && i < len(snapshots)-1 {
				return
			}
			if err != nil || modules.Memo || !modules.AI {
				t.Errorf("snapshot %d modules = %+v, err = %v", i, modules, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if _, err := SaveSnapshot(snapshots[0]); !errors.Is(err, ErrSupersededSnapshot) {
		t.Fatalf("delayed save = %v", err)
	}
	saved, err := Load()
	if err != nil || len(saved.Directories) != 1 || saved.Directories[0].Path != "directory-19" || saved.Modules.Memo {
		t.Fatalf("saved config = %+v, err = %v", saved, err)
	}
}

func TestSnapshotRejectsCorruptConfigAndCanRetry(t *testing.T) {
	path := writeConfigFile(t, `{}`)
	cfg := Default()
	cfg.AutoLaunch = true
	snapshot, err := cfg.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	const corrupt = `{"ai":false}`
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveSnapshot(snapshot); err == nil {
		t.Fatal("overwrote damaged config")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != corrupt {
		t.Fatalf("damaged bytes changed: %q, %v", data, err)
	}
	degraded, err := Load()
	if err == nil {
		t.Fatal("expected degraded config")
	}
	if err := os.WriteFile(path, []byte(`{"modules":{"vpn":false}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := degraded.Clone().Snapshot(); err == nil {
		t.Fatal("clone lost read-only guard after disk repair")
	}
	if mods, err := SaveSnapshot(snapshot); err != nil || mods.VPN {
		t.Fatalf("retry: %+v, %v", mods, err)
	}
}
