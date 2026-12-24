package memo

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Mirrors the review buttons: 不认识 (hard) → tomorrow and reset, 认识 (known)
// → 3+2·level days, 很熟 (mastered) → 14+3·level days.
func TestApplyReviewIntervals(t *testing.T) {
	now := time.Date(2026, 10, 28, 15, 0, 0, 0, time.Local)
	days := func(e VocabEntry) int {
		return int(time.Unix(e.NextReviewAt, 0).Sub(now).Hours()/24 + 0.5)
	}
	if e := ApplyReview(VocabEntry{ReviewLevel: 3}, "hard", now); e.ReviewLevel != 0 || days(e) != 1 {
		t.Fatalf("hard: level %d, %d days", e.ReviewLevel, days(e))
	}
	if e := ApplyReview(VocabEntry{ReviewLevel: 0}, "known", now); e.ReviewLevel != 1 || days(e) != 5 {
		t.Fatalf("known: level %d, %d days", e.ReviewLevel, days(e))
	}
	if e := ApplyReview(VocabEntry{ReviewLevel: 0}, "mastered", now); e.ReviewLevel != 2 || days(e) != 20 {
		t.Fatalf("mastered: level %d, %d days", e.ReviewLevel, days(e))
	}
}

func TestMemoSnapshotsAndCleanup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "memos.json")
	st, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(dir, "folder")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	item := Item{ID: "one", Tags: []string{"safe"}, Attachments: []Attachment{{ManagedPath: blocked}, {ManagedPath: filepath.Join(dir, "missing")}}}
	if _, err := st.SaveMemo(item); err != nil {
		t.Fatal(err)
	}
	item.Tags[0] = "caller"
	st.AllMemos()[0].Attachments[0].ManagedPath = ""
	snapshot, _ := st.Memo("one")
	snapshot.Tags[0] = "reader"
	word := VocabEntry{ID: "v", Tags: []string{"tag"}, Collocations: []Collocation{{Pattern: "ok"}}}
	if _, err := st.SaveVocab(word); err != nil {
		t.Fatal(err)
	}
	word.Tags[0] = "caller"
	st.AllVocab()[0].Collocations[0].Pattern = ""
	if v := st.AllVocab()[0]; v.Tags[0] != "tag" || v.Collocations[0].Pattern != "ok" {
		t.Fatal(v)
	}
	if _, err := st.CleanupAttachmentsChecked(dir, 1); err == nil {
		t.Fatal("expected failed removal")
	}
	got, _ := st.Memo("one")
	if got.Tags[0] != "safe" || got.Attachments[0].ManagedPath != blocked || got.Attachments[0].CleanedAt != 0 || got.Attachments[1].CleanedAt == 0 {
		t.Fatal(got)
	}
	if _, _, err := st.DeleteMemo("one"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateMemo("one", func(*Item) error { return nil }); err == nil || len(st.AllMemos()) != 0 {
		t.Fatal("resurrected memo")
	}
}

func TestCorruptMemoReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memos.json")
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := New(path)
	if err == nil || st == nil {
		t.Fatal("no diagnostic")
	}
	if _, err := st.SaveMemo(Item{ID: "bad"}); err == nil || len(st.AllMemos()) != 0 {
		t.Fatal("write permitted")
	}
	if _, err := st.SaveVocab(VocabEntry{}); err == nil {
		t.Fatal("vocab write permitted")
	}
	copies, _ := filepath.Glob(path + ".corrupt-*")
	if len(copies) != 1 {
		t.Fatal(copies)
	}
	for _, p := range []string{path, copies[0]} {
		if b, _ := os.ReadFile(p); string(b) != "{" {
			t.Fatal("lost invalid bytes")
		}
	}
}

func TestQuarantineRollbackAndConcurrentRestore(t *testing.T) {
	for _, op := range []string{"cleanup", "attachment", "memo"} {
		t.Run(op, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "copy")
			db := filepath.Join(t.TempDir(), "memos.json")
			st, err := New(db)
			if err != nil {
				t.Fatal(err)
			}
			item := Item{ID: "m", Attachments: []Attachment{{ID: "copy", ManagedPath: file}}}
			if _, err := st.SaveMemo(item); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			remove := func() error {
				switch op {
				case "cleanup":
					_, err := st.CleanupAttachmentsChecked(dir, 1)
					return err
				case "attachment":
					_, err := st.DeleteAttachment("m", "copy", dir)
					return err
				default:
					_, _, err := st.DeleteMemoFiles("m", dir)
					return err
				}
			}
			st.path = t.TempDir() // replacement of an existing directory must fail
			if remove() == nil {
				t.Fatal("metadata commit succeeded")
			}
			if b, err := os.ReadFile(file); err != nil || string(b) != "old" {
				t.Fatal("lost attachment", err)
			}
			if got, ok := st.Memo("m"); !ok || len(got.Attachments) != 1 || got.Attachments[0].CleanedAt != 0 {
				t.Fatal("mutated metadata")
			}
			st.path = db
			before, err := os.ReadFile(db)
			if err != nil {
				t.Fatal(err)
			}
			start := make(chan struct{})
			done := make(chan error, 2)
			go func() { <-start; done <- remove() }()
			go func() {
				<-start
				done <- st.Restore(func(reload func() error) error {
					if err := os.WriteFile(file, []byte("new"), 0600); err != nil {
						return err
					}
					if err := os.WriteFile(db, before, 0600); err != nil {
						return err
					}
					return reload()
				})
			}()
			close(start)
			for range 2 {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			got, ok := st.Memo("m")
			active := ok && len(got.Attachments) == 1 && got.Attachments[0].CleanedAt == 0
			b, err := os.ReadFile(file)
			if active && (err != nil || string(b) != "new") || !active && !os.IsNotExist(err) {
				t.Fatal("diverged file and metadata", active, err)
			}
		})
	}
}
