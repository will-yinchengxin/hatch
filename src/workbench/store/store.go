package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"hatch/core/config"
	"hatch/core/fsutil"
)

// Store persists the scanned script list between app restarts.
type Store struct {
	mu   sync.RWMutex
	path string
	data storeData
}

type storeData struct {
	Scripts []config.ScriptMeta `json:"scripts"`
}

func defaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Hatch", "scripts.json"), nil
}

// New loads (or initialises) the store from the default path.
// Falls back to a temp path if the OS config dir is unavailable.
func New() (*Store, error) {
	path, err := defaultPath()
	if err != nil {
		path = filepath.Join(os.TempDir(), "hatch", "scripts.json")
	}
	return NewWithPath(path)
}

// NewWithPath creates a store backed by the given file path.
func NewWithPath(path string) (*Store, error) {
	s := &Store{path: path}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// Corrupt JSON → start fresh rather than crash.
	if err := json.Unmarshal(data, &s.data); err != nil {
		s.data = storeData{}
	}
	return nil
}

func (s *Store) save(snapshot storeData) error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(s.path, data, 0o600)
}

// All returns a copy of all stored scripts.
func (s *Store) All() []config.ScriptMeta {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]config.ScriptMeta, len(s.data.Scripts))
	for i, meta := range s.data.Scripts {
		out[i] = meta.Clone()
	}
	return out
}

// Replace overwrites the entire script list and persists to disk.
func (s *Store) Replace(scripts []config.ScriptMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]config.ScriptMeta, len(scripts))
	for i, meta := range scripts {
		next[i] = meta.Clone()
	}
	return s.commit(next)
}

// UpdateMeta updates a single script's metadata by path and persists.
func (s *Store) UpdateMeta(meta config.ScriptMeta) error {
	return s.UpdateMetas([]config.ScriptMeta{meta})
}

// UpdateMetas merges a directory scan in one write, leaving unscanned paths
// untouched. Match the first stored occurrence and append new paths in order.
func (s *Store) UpdateMetas(updates []config.ScriptMeta) error {
	if len(updates) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	next := slices.Clone(s.data.Scripts)
	index := make(map[string]int, len(next))
	for i := range next {
		path := next[i].Path
		if _, exists := index[path]; !exists {
			index[path] = i
		}
	}
	for _, meta := range updates {
		if i, exists := index[meta.Path]; exists {
			next[i] = meta.Clone()
		} else {
			index[meta.Path] = len(next)
			next = append(next, meta.Clone())
		}
	}
	return s.commit(next)
}

// commit requires the write lock. Publish only after persistence succeeds.
func (s *Store) commit(next []config.ScriptMeta) error {
	data := storeData{Scripts: next}
	if err := s.save(data); err != nil {
		return err
	}
	s.data = data
	return nil
}
