// Package fsutil holds small filesystem helpers shared by every Hatch module:
// Hatch data-dir resolution, timestamped backups, recursive copies and path
// containment checks.
package fsutil

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// AppDataDir returns ~/Library/Application Support/Hatch joined with elem.
// It does not create the directory.
func AppDataDir(elem ...string) (string, error) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{cfgDir, "Hatch"}, elem...)...), nil
}

// AppDataPath is AppDataDir without the error: when the user config dir cannot
// be resolved it falls back to $TMPDIR/hatch so callers always get a usable path.
func AppDataPath(elem ...string) string {
	if dir, err := AppDataDir(elem...); err == nil {
		return dir
	}
	return filepath.Join(append([]string{os.TempDir(), "hatch"}, elem...)...)
}

// EnsureDir creates dir (and parents) and returns it.
func EnsureDir(dir string) (string, error) {
	return dir, os.MkdirAll(dir, 0o755)
}

// PrivateDir also tightens directories created by older versions. Use only
// for Hatch-owned folders, never a user-selected shared directory.
func PrivateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("unsafe private directory: %s", path)
	}
	if info.Mode().Perm() == 0700 {
		return nil
	}
	return os.Chmod(path, 0700)
}

// Backup copies path to "<path>.hatch-backup-<YYYYMMDD-HHMMSS>" (with a numeric
// suffix on collision) and returns the backup path.
func Backup(path string) (string, error) {
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()

	stamp := time.Now().Format("20060102-150405")
	for i := 0; ; i++ {
		suffix := stamp
		if i > 0 {
			suffix = fmt.Sprintf("%s-%d", stamp, i)
		}
		dst := path + ".hatch-backup-" + suffix
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return "", err
		}
		if err := out.Sync(); err != nil {
			out.Close()
			return "", err
		}
		if err := out.Close(); err != nil {
			return "", err
		}
		return dst, nil
	}
}

// BackupIfExists runs Backup only when path exists.
func BackupIfExists(path string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	_, err := Backup(path)
	return err
}

// WriteWithBackup backs up an existing file, ensures the parent dir exists and
// writes data. It is the standard way Hatch rewrites third-party config files.
func WriteWithBackup(path string, data []byte, perm os.FileMode) error {
	if err := BackupIfExists(path); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return ReplaceFile(path, data, perm)
}

// ReplaceFile preserves the target and its permissions when editing user files.
// AtomicWriteFile itself must never follow links for archive or PID writes.
func ReplaceFile(path string, data []byte, perm os.FileMode) error {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			path, err = filepath.EvalSymlinks(path)
			if err != nil {
				return err
			}
			info, err = os.Stat(path)
			if err != nil {
				return err
			}
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("not a regular file: %s", path)
		}
		perm = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	return AtomicWriteFile(path, data, perm)
}

// CorruptCopy leaves the original in place and returns the read-only diagnostic.
func CorruptCopy(path string, data []byte, cause error) error {
	dst := fmt.Sprintf("%s.corrupt-%d", path, time.Now().UnixNano())
	if err := AtomicWriteFile(dst, data, 0600); err != nil {
		return fmt.Errorf("%s read-only: %w (backup failed: %v)", path, cause, err)
	}
	return fmt.Errorf("%s read-only: %w (backup: %s)", path, cause, dst)
}

func ReadLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return b, err
}

// DirExists reports whether path is an existing directory.
func DirExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// OpenRegularNoFollow rejects redirected parents and special files. Check the
// opened inode too, so a replacement between Lstat and open cannot be read.
func OpenRegularNoFollow(path string) (*os.File, error) {
	if err := CheckDirPath(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("unsafe file: %s", path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		f.Close()
		return nil, fmt.Errorf("file changed while opening: %s", path)
	}
	return f, nil
}

// CopyDir copies a tree of real directories and regular files only.
func CopyDir(src, dst string) error {
	if err := CheckDirPath(src); err != nil {
		return err
	}
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		// Walk supplies Lstat information, including for directory links.
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in source: %s", path)
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			if err := CheckDirPath(target); err != nil {
				return err
			}
			return os.MkdirAll(target, info.Mode())
		}
		in, err := OpenRegularNoFollow(path)
		if err != nil {
			return err
		}
		defer in.Close()
		return AtomicWrite(target, info.Mode().Perm(), func(out io.Writer) error {
			_, err := io.Copy(out, in)
			return err
		})
	})
}

// CopyFileWithMime copies src to a new file dst (failing if dst exists) and
// returns the sniffed MIME type of src.
func CopyFileWithMime(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	var head bytes.Buffer
	tee := io.TeeReader(io.LimitReader(in, 512), &head)
	_, _ = io.Copy(io.Discard, tee)
	mimeType := http.DetectContentType(head.Bytes())
	if extType := mime.TypeByExtension(filepath.Ext(src)); extType != "" && mimeType == "application/octet-stream" {
		mimeType = extType
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Close()); err != nil {
		return "", errors.Join(err, os.Remove(dst))
	}
	return mimeType, nil
}

// ExpandHome expands a leading "~" or "~/" to the user's home directory.
func ExpandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if path == "~" {
				return home
			}
			return filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	return path
}

// IsPathInside reports whether path is strictly inside root (after ~ expansion).
func IsPathInside(path, root string) bool {
	path = ExpandHome(path)
	root = ExpandHome(root)
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && rel != ".."
}

// textSniffLen is how many leading bytes ReadTextFile scans for NUL bytes.
const textSniffLen = 8000

// TextFile is the result of ReadTextFile. Content is empty when Binary is set.
type TextFile struct {
	Content   string `json:"content"`
	Size      int64  `json:"size"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
}

// ReadTextFile reads at most max bytes of path as UTF-8 text without loading
// larger files whole. A NUL byte in the first 8 KB or invalid UTF-8 marks the
// file Binary; a file larger than max returns its first max bytes, Truncated.
func ReadTextFile(path string, max int64) (TextFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return TextFile{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return TextFile{}, err
	}
	out := TextFile{Size: st.Size(), Truncated: st.Size() > max}
	b, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return TextFile{}, err
	}
	if out.Truncated {
		b = trimPartialRune(b)
	}
	if bytes.IndexByte(b[:min(len(b), textSniffLen)], 0) >= 0 || !utf8.Valid(b) {
		out.Binary = true
		return out, nil
	}
	out.Content = string(b)
	return out, nil
}

// trimPartialRune drops a multi-byte rune cut off at the end of b.
func trimPartialRune(b []byte) []byte {
	for k := 0; k < utf8.UTFMax && k < len(b); k++ {
		if utf8.Valid(b[:len(b)-k]) {
			return b[:len(b)-k]
		}
	}
	return b
}

// CheckDirPath rejects redirection through any existing component. macOS
// exposes /tmp and /var as system aliases for their /private counterparts.
func CheckDirPath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) == "/" || filepath.Clean(path) != path {
		return fmt.Errorf("unsafe directory: %q", path)
	}
	for dir := path; dir != "/"; dir = filepath.Dir(dir) {
		if dir == "/tmp" || dir == "/var" {
			if target, err := filepath.EvalSymlinks(dir); err == nil && target == "/private"+dir {
				break
			}
		}
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("unsafe directory component: %s", dir)
		}
	}
	return nil
}
