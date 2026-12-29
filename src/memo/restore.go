package memo

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

// Rebase preserves monthly ImportAttachment folders and older flat copies.
func (d *Data) Rebase(root string) error {
	for i := range d.Memos {
		for j := range d.Memos[i].Attachments {
			att := &d.Memos[i].Attachments[j]
			if att.ManagedPath == "" {
				continue
			}
			base := filepath.Base(att.ManagedPath)
			if base == "." || base == ".." || base == "/" {
				return fmt.Errorf("invalid managed attachment path")
			}
			month := filepath.Base(filepath.Dir(att.ManagedPath))
			if date, err := time.Parse("2006-01", month); err == nil && date.Format("2006-01") == month {
				base = filepath.Join(month, base)
			}
			att.ManagedPath = filepath.Join(root, base)
		}
	}
	return nil
}

// ErrRecoveryRequired freezes mutations when the disk snapshot is uncertain.
var ErrRecoveryRequired = errors.New("备忘录存储需人工恢复")

// Restore holds the same lock as attachment quarantine and metadata writes.
// The transaction invokes reload before releasing its rollback evidence.
func (s *Store) Restore(transaction func(reload func() error) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := &Store{path: s.path}
	if err := transaction(candidate.load); err != nil {
		if errors.Is(err, ErrRecoveryRequired) {
			s.readOnly = err
		}
		return err
	}
	s.data = candidate.data
	s.reindex()
	s.readOnly = nil
	return nil
}

// WithSnapshot prevents export from observing quarantined files.
func (s *Store) WithSnapshot(export func() error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return export()
}
