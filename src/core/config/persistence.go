package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"hatch/core/fsutil"
)

// Snapshot owns a detached config and its ordering at capture time.
type Snapshot struct {
	cfg      *Config
	path     string
	sequence uint64
}

var snapshotSequence atomic.Uint64

var persistence struct {
	sync.Mutex
	committed map[string]uint64
}

var ErrSupersededSnapshot = errors.New("config snapshot superseded by a newer save")

// Snapshot captures a config for persistence after releasing the caller's lock.
func (c *Config) Snapshot() (Snapshot, error) {
	snapshot, err := c.capture()
	if err == nil {
		snapshot.cfg = c.Clone()
	}
	return snapshot, err
}

func (c *Config) capture() (Snapshot, error) {
	if c.readOnly != nil {
		return Snapshot{}, c.readOnly
	}
	path, err := defaultPath()
	if err != nil {
		return Snapshot{}, err
	}
	sequence := snapshotSequence.Add(1)
	return Snapshot{cfg: c, path: path, sequence: sequence}, nil
}

// SaveSnapshot serializes the disk read, encoding and atomic replacement. A
// delayed save cannot overwrite a newer committed snapshot for the same path.
func SaveSnapshot(snapshot Snapshot) (Modules, error) {
	return saveSnapshot(snapshot, nil)
}

// SaveModulesSnapshot is the only save that replaces hand-edited modules.
func SaveModulesSnapshot(snapshot Snapshot, modules Modules) (Modules, error) {
	return saveSnapshot(snapshot, &modules)
}

func saveSnapshot(snapshot Snapshot, modules *Modules) (Modules, error) {
	if snapshot.cfg == nil {
		return Modules{}, errors.New("empty config snapshot")
	}
	persistence.Lock()
	defer persistence.Unlock()
	if snapshot.sequence <= persistence.committed[snapshot.path] {
		return Modules{}, ErrSupersededSnapshot
	}
	cfg := *snapshot.cfg
	if onDisk, err := readModules(snapshot.path); err == nil {
		cfg.Modules = onDisk
	} else if !os.IsNotExist(err) {
		return Modules{}, fmt.Errorf("refusing to overwrite config: %w", err)
	}
	if modules != nil {
		cfg.Modules = modules.Normalized()
	}
	data, err := json.MarshalIndent(&cfg, "", "  ")
	if err != nil {
		return Modules{}, err
	}
	if err := os.MkdirAll(filepath.Dir(snapshot.path), 0o755); err != nil {
		return Modules{}, err
	}
	if err := fsutil.AtomicWriteFile(snapshot.path, data, 0o600); err != nil {
		return Modules{}, err
	}
	if persistence.committed == nil {
		persistence.committed = make(map[string]uint64)
	}
	persistence.committed[snapshot.path] = snapshot.sequence
	return cfg.Modules, nil
}

// Save persists an exclusively owned config and updates its cached modules.
func (c *Config) Save() error {
	snapshot, err := c.capture()
	if err != nil {
		return err
	}
	modules, err := SaveSnapshot(snapshot)
	if err == nil {
		c.Modules = modules
	}
	return err
}
