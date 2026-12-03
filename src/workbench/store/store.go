package store

import (
	"encoding/json"
	"os"
	"path/filepath"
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

func (s *Store) save() error {
	if s.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.data, "", "  ")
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
	previous := s.data.Scripts
	s.data.Scripts = make([]config.ScriptMeta, len(scripts))
	for i, meta := range scripts {
		s.data.Scripts[i] = meta.Clone()
	}
	if err := s.save(); err != nil {
		s.data.Scripts = previous
		return err
	}
	return nil
}

// UpdateMeta updates a single script's metadata by path and persists.
func (s *Store) UpdateMeta(meta config.ScriptMeta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, sc := range s.data.Scripts {
		if sc.Path == meta.Path {
			s.data.Scripts[i] = meta.Clone()
			if err := s.save(); err != nil {
				s.data.Scripts[i] = sc
				return err
			}
			return nil
		}
	}
	s.data.Scripts = append(s.data.Scripts, meta.Clone())
	if err := s.save(); err != nil {
		s.data.Scripts = s.data.Scripts[:len(s.data.Scripts)-1]
		return err
	}
	return nil
}
