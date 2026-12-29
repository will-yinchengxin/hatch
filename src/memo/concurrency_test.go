package memo

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestAtomicImportAndCompensate(t *testing.T) {
	dir := t.TempDir()
	src, root := filepath.Join(dir, "source.txt"), filepath.Join(dir, "files")
	if err := os.WriteFile(src, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := New(filepath.Join(dir, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportAndAttachMemoFile("missing", src, "", "file", root); err == nil {
		t.Fatal("missing target accepted")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("copied before validation")
	}
	if _, err := st.SaveMemo(Item{ID: "m"}); err != nil {
		t.Fatal(err)
	}
	item, err := st.ImportAndAttachMemoFile("m", src, "label", "file", root)
	if err != nil || len(item.Attachments) != 1 || item.Attachments[0].Label != "label" {
		t.Fatal(item, err)
	}
	copyPath := item.Attachments[0].ManagedPath
	if b, err := os.ReadFile(copyPath); err != nil || string(b) != "preserve" {
		t.Fatal(err)
	}
	st, err = New(st.path)
	if err != nil {
		t.Fatal(err)
	}
	if saved, ok := st.Memo("m"); !ok || len(saved.Attachments) != 1 {
		t.Fatal("not durable")
	}
	// Reproduce a delete exactly between copy and conditional commit.
	att, err := ImportAttachment(src, "", "file", root)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.DeleteMemoFiles("m", root); err != nil || !ok {
		t.Fatal(err)
	}
	if _, err := st.attachImported("m", att, root); err == nil {
		t.Fatal("resurrected deleted item")
	}
	for _, path := range []string{copyPath, att.ManagedPath} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("orphan", path, err)
		}
	}
	if b, err := os.ReadFile(src); err != nil || string(b) != "preserve" {
		t.Fatal("source removed", err)
	}
}

func TestUpdateVocabSerialReviews(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "memos.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"other", "w"} {
		if _, err := s.SaveVocab(VocabEntry{ID: id, Word: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteVocab("other"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.UpdateVocab("w", func(v *VocabEntry) error { *v = ApplyReview(*v, "known", time.Now()); return nil })
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := s.AllVocab(); len(got) != 1 || got[0].ReviewLevel != 20 {
		t.Fatal(got)
	}
	if _, err := s.UpdateVocab("other", func(*VocabEntry) error { return nil }); err == nil {
		t.Fatal("recreated deleted word")
	}
}

func TestFailedCommitRollsBackReviewAndAttachment(t *testing.T) {
	dir := t.TempDir()
	st, err := New(filepath.Join(dir, "store.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.SaveVocab(VocabEntry{ID: "w", Tags: []string{"before"}}); err != nil {
		t.Fatal(err)
	}
	if _, err = st.SaveMemo(Item{ID: "m"}); err != nil {
		t.Fatal(err)
	}
	source := st.path
	st.path = filepath.Join(source, "cannot-write")
	_, err = st.UpdateVocab("w", func(entry *VocabEntry) error { entry.Tags[0] = "after"; return nil })
	if err == nil || st.AllVocab()[0].Tags[0] != "before" {
		t.Fatal("failed edit escaped")
	}
	root := filepath.Join(dir, "files")
	for _, dir := range []string{root, root + "/"} {
		if _, err = st.ImportAndAttachMemoFile("m", source, "", "file", dir); err == nil {
			t.Fatal("unexpected commit")
		}
	}
	if row, ok := st.Memo("m"); !ok || len(row.Attachments) != 0 {
		t.Fatal("attachment metadata escaped")
	}
	paths, err := filepath.Glob(filepath.Join(root, "*", "*"))
	if err != nil || len(paths) > 0 {
		t.Fatal("orphan after commit error", paths, err)
	}
}
