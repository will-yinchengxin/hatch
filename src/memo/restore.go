package memo

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Restore prevents memo updates while a backup writes the store. Managed
// attachments are flat and use unique names, so restored files can be moved
// between configured attachment roots.
func (s *Store) Restore(filesDir string, restore func() (int, error)) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	count, restoreErr := restore()
	if count == 0 {
		return 0, restoreErr
	}
	raw, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return count, restoreErr
	}
	if err != nil {
		return count, errors.Join(restoreErr, err)
	}
	var restored Data
	if err := json.Unmarshal(raw, &restored); err != nil {
		return count, errors.Join(restoreErr, err)
	}
	s.data = restored
	rebased := false
	for i := range s.data.Memos {
		for j := range s.data.Memos[i].Attachments {
			att := &s.data.Memos[i].Attachments[j]
			if att.ManagedPath == "" {
				continue
			}
			path := filepath.Join(filesDir, filepath.Base(att.ManagedPath))
			if path != att.ManagedPath {
				if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
					att.ManagedPath = path
					rebased = true
				}
			}
		}
	}
	if rebased {
		restoreErr = errors.Join(restoreErr, s.saveLocked())
	}
	return count, restoreErr
}
