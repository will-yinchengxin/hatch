package memo

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"hatch/core/fsutil"
)

type Attachment struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // link | image | file
	Label       string `json:"label"`
	URL         string `json:"url,omitempty"`
	SourcePath  string `json:"sourcePath,omitempty"`
	ManagedPath string `json:"managedPath,omitempty"`
	Mime        string `json:"mime,omitempty"`
	Size        int64  `json:"size,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	CleanedAt   int64  `json:"cleanedAt,omitempty"`
}

type Item struct {
	ID             string       `json:"id"`
	Title          string       `json:"title"`
	Body           string       `json:"body,omitempty"`
	Date           string       `json:"date"`   // YYYY-MM-DD
	Status         string       `json:"status"` // todo | done
	Priority       string       `json:"priority,omitempty"`
	Tags           []string     `json:"tags,omitempty"`
	ReminderAt     int64        `json:"reminderAt,omitempty"`
	ReminderMode   string       `json:"reminderMode,omitempty"` // banner | sound | both
	ReminderSentAt int64        `json:"reminderSentAt,omitempty"`
	Attachments    []Attachment `json:"attachments,omitempty"`
	CreatedAt      int64        `json:"createdAt"`
	UpdatedAt      int64        `json:"updatedAt"`
}

type Collocation struct {
	Pattern string `json:"pattern"`
	Meaning string `json:"meaning,omitempty"`
	Example string `json:"example,omitempty"`
}

type VocabEntry struct {
	ID             string        `json:"id"`
	Word           string        `json:"word"`
	Chinese        string        `json:"chinese"`
	Phonetic       string        `json:"phonetic,omitempty"`
	PartOfSpeech   string        `json:"partOfSpeech,omitempty"`
	Collocations   []Collocation `json:"collocations,omitempty"`
	Example        string        `json:"example,omitempty"`
	AudioURL       string        `json:"audioUrl,omitempty"`
	Tags           []string      `json:"tags,omitempty"`
	ReviewLevel    int           `json:"reviewLevel,omitempty"`
	NextReviewAt   int64         `json:"nextReviewAt,omitempty"`
	LastReviewedAt int64         `json:"lastReviewedAt,omitempty"`
	CreatedAt      int64         `json:"createdAt"`
	UpdatedAt      int64         `json:"updatedAt"`
}

type Data struct {
	Memos []Item       `json:"memos"`
	Vocab []VocabEntry `json:"vocab"`
}

type Store struct {
	mu                    sync.RWMutex
	path                  string
	data                  Data
	readOnly              error
	memoIndex, vocabIndex map[string]int
}

func New(path string) (*Store, error) {
	s := &Store{path: path}
	if err := s.load(); err != nil {
		s.readOnly = err
		return s, err
	}
	s.reindex()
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
	var decoded *Data
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fsutil.CorruptCopy(s.path, data, err)
	}
	if decoded == nil {
		return fsutil.CorruptCopy(s.path, data, fmt.Errorf("expected memo object"))
	}
	s.data = *decoded
	return nil
}

func (s *Store) reindex() {
	s.memoIndex = make(map[string]int, len(s.data.Memos))
	for i := len(s.data.Memos) - 1; i >= 0; i-- {
		s.memoIndex[s.data.Memos[i].ID] = i
	}
	s.vocabIndex = make(map[string]int, len(s.data.Vocab))
	for i := len(s.data.Vocab) - 1; i >= 0; i-- {
		s.vocabIndex[s.data.Vocab[i].ID] = i
	}
}

// commitLocked publishes the new snapshot only after a successful write.
func (s *Store) commitLocked(next Data) error {
	if s.readOnly != nil {
		return s.readOnly
	}
	prev := s.data
	s.data = next
	if err := s.saveLocked(); err != nil {
		s.data = prev
		return err
	}
	// Edits preserve order and IDs. Only insert/delete changes positions.
	if len(next.Memos) != len(prev.Memos) || len(next.Vocab) != len(prev.Vocab) {
		s.reindex()
	}
	return nil
}

func (s *Store) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(s.path, data, 0o600)
}

func cloneItem(v Item) Item {
	v.Tags = slices.Clone(v.Tags)
	v.Attachments = slices.Clone(v.Attachments)
	return v
}

func cloneVocab(v VocabEntry) VocabEntry {
	v.Tags = slices.Clone(v.Tags)
	v.Collocations = slices.Clone(v.Collocations)
	return v
}

func (s *Store) AllMemos() []Item {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Item, len(s.data.Memos))
	for i, v := range s.data.Memos {
		out[i] = cloneItem(v)
	}
	return out
}

func (s *Store) SaveMemo(item Item) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	next.Memos = slices.Clone(next.Memos)
	if i, ok := s.memoIndex[item.ID]; ok {
		next.Memos[i] = cloneItem(item)
		return item, s.commitLocked(next)
	}
	next.Memos = append(next.Memos, cloneItem(item))
	return item, s.commitLocked(next)
}

// UpdateMemo applies a conditional edit to the latest value without upserting.
func (s *Store) UpdateMemo(id string, edit func(*Item) error) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly != nil {
		return Item{}, s.readOnly
	}
	if i, ok := s.memoIndex[id]; ok {
		item := cloneItem(s.data.Memos[i])
		if err := edit(&item); err != nil {
			return Item{}, err
		}
		item.ID = id
		next := s.data
		next.Memos = slices.Clone(next.Memos)
		next.Memos[i] = cloneItem(item)
		return item, s.commitLocked(next)
	}
	return Item{}, fmt.Errorf("memo not found: %s", id)
}

func (s *Store) DeleteMemo(id string) (Item, bool, error) {
	return s.DeleteMemoFiles(id, "")
}

func (s *Store) DeleteMemoFiles(id, root string) (Item, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly != nil {
		return Item{}, false, s.readOnly
	}
	if i, ok := s.memoIndex[id]; ok {
		item := s.data.Memos[i]
		next := s.data
		next.Memos = slices.Delete(slices.Clone(next.Memos), i, i+1)
		_, err := s.commitFilesLocked(next, root, item.Attachments)
		return cloneItem(item), true, err
	}
	return Item{}, false, nil
}

func (s *Store) Memo(id string) (Item, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if i, ok := s.memoIndex[id]; ok {
		return cloneItem(s.data.Memos[i]), true
	}
	return Item{}, false
}

func (s *Store) AllVocab() []VocabEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]VocabEntry, len(s.data.Vocab))
	for i, v := range s.data.Vocab {
		out[i] = cloneVocab(v)
	}
	return out
}

func (s *Store) SaveVocab(entry VocabEntry) (VocabEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data
	next.Vocab = slices.Clone(next.Vocab)
	if i, ok := s.vocabIndex[entry.ID]; ok {
		next.Vocab[i] = cloneVocab(entry)
		return entry, s.commitLocked(next)
	}
	next.Vocab = append(next.Vocab, cloneVocab(entry))
	return entry, s.commitLocked(next)
}

// UpdateVocab edits the latest entry without upserting or cloning unrelated entries.
func (s *Store) UpdateVocab(id string, edit func(*VocabEntry) error) (VocabEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly != nil {
		return VocabEntry{}, s.readOnly
	}
	i, ok := s.vocabIndex[id]
	if !ok {
		return VocabEntry{}, fmt.Errorf("word not found: %s", id)
	}
	entry := cloneVocab(s.data.Vocab[i])
	if err := edit(&entry); err != nil {
		return VocabEntry{}, err
	}
	entry.ID = id
	// The write lock keeps this slot private through persistence/rollback.
	previous := s.data.Vocab[i]
	s.data.Vocab[i] = cloneVocab(entry)
	if err := s.saveLocked(); err != nil {
		s.data.Vocab[i] = previous
		return VocabEntry{}, err
	}
	return entry, nil
}

func (s *Store) DeleteVocab(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly != nil {
		return s.readOnly
	}
	if i, ok := s.vocabIndex[id]; ok {
		next := s.data
		next.Vocab = slices.Delete(slices.Clone(next.Vocab), i, i+1)
		return s.commitLocked(next)
	}
	return nil
}
