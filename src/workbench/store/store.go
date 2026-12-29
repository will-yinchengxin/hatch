package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"

	"hatch/core/config"
	"hatch/core/fsutil"
)

// Store persists the scanned script list between app restarts.
type Store struct {
	mu     sync.RWMutex
	path   string
	data   storeData
	byPath map[string]int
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
	if err := s.load(false); err != nil {
		return nil, err
	}
	s.reindex()
	return s, nil
}

// ReloadStrict must not silently turn a failed restore into an empty cache.
func ReloadStrict() (*Store, error) {
	path, err := defaultPath()
	if err != nil {
		return nil, err
	}
	s := &Store{path: path}
	if err := s.load(true); err != nil {
		return nil, err
	}
	s.reindex()
	return s, nil
}

func (s *Store) load(strict bool) error {
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	// Corrupt JSON → start fresh rather than crash.
	if err := json.Unmarshal(data, &s.data); err != nil {
		if strict {
			return err
		}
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
	// nil and explicitly empty Args have different UI semantics.
	if s.data.Scripts != nil && slices.EqualFunc(s.data.Scripts, scripts, func(a, b config.ScriptMeta) bool {
		return reflect.DeepEqual(a, b)
	}) {
		return nil
	}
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
	s.reindex()
	return nil
}

func (s *Store) reindex() {
	s.byPath = make(map[string]int, len(s.data.Scripts))
	for i, m := range s.data.Scripts {
		if _, ok := s.byPath[m.Path]; !ok {
			s.byPath[m.Path] = i
		}
	}
}

func (s *Store) Get(path string) (config.ScriptMeta, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	i, ok := s.byPath[path]
	if !ok {
		return config.ScriptMeta{}, false
	}
	return s.data.Scripts[i].Clone(), true
}

// ReplaceDir commits a successful scan, including an empty result.
func (s *Store) ReplaceDir(dir string, updates []config.ScriptMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]config.ScriptMeta, 0, len(s.data.Scripts))
	for _, m := range s.data.Scripts {
		if filepath.Dir(m.Path) != filepath.Clean(dir) {
			next = append(next, m)
		}
	}
	for _, m := range updates {
		next = append(next, m.Clone())
	}
	return s.commit(next)
}

// SchedulePaths avoids cloning unrelated environment, arguments and presets.
func (s *Store) SchedulePaths() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	paths := make([]string, len(s.data.Scripts))
	for i, m := range s.data.Scripts {
		paths[i] = m.Path
	}
	return paths
}
