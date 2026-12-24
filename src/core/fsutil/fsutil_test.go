package fsutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadTextFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	tf, err := ReadTextFile(write("ok.sh", []byte("#!/bin/zsh\necho 你好\n")), 1024)
	if err != nil || tf.Binary || tf.Truncated || tf.Content != "#!/bin/zsh\necho 你好\n" {
		t.Fatalf("text file: %+v %v", tf, err)
	}

	tf, _ = ReadTextFile(write("bin", []byte("\xcf\xfa\xed\xfe\x00\x00\x01")), 1024)
	if !tf.Binary || tf.Content != "" || tf.Size != 7 {
		t.Fatalf("binary file: %+v", tf)
	}

	// "你" is 3 bytes; cutting at 4 bytes must not split it into invalid UTF-8.
	tf, _ = ReadTextFile(write("big.txt", []byte("a你好"+strings.Repeat("x", 100))), 4)
	if tf.Binary || !tf.Truncated || tf.Content != "a你" {
		t.Fatalf("truncated file: %+v", tf)
	}
}

func TestWriteWithBackupSymlinkAndMode(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	link := filepath.Join(dir, "link")
	if err := os.WriteFile(target, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", link); err != nil {
		t.Fatal(err)
	}
	old, _ := os.Stat(target)
	if err := WriteWithBackup(link, []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	now, _ := os.Stat(target)
	if now.Mode().Perm() != 0600 || os.SameFile(old, now) {
		t.Fatal("not an atomic, mode-preserving replacement")
	}
	if _, err := os.Readlink(link); err != nil {
		t.Fatal(err)
	}
	backups, _ := filepath.Glob(link + ".hatch-backup-*")
	if len(backups) != 1 {
		t.Fatal(backups)
	}
	if b, _ := os.ReadFile(backups[0]); string(b) != "old" {
		t.Fatal("backup mismatch")
	}
	if b, _ := os.ReadFile(link); string(b) != "new" {
		t.Fatal("target mismatch")
	}
}

func TestCopyDirRejectsNestedLinks(t *testing.T) {
	outside := t.TempDir()
	file := filepath.Join(outside, "private")
	if err := os.WriteFile(file, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{file, outside} {
		src, dst := t.TempDir(), t.TempDir()
		if err := os.Symlink(target, filepath.Join(src, "entry")); err != nil {
			t.Fatal(err)
		}
		if err := CopyDir(src, dst); err == nil {
			t.Fatal("copied link", target)
		}
		if _, err := os.Lstat(filepath.Join(dst, "entry")); !os.IsNotExist(err) {
			t.Fatal("leaked content", err)
		}
	}
}
