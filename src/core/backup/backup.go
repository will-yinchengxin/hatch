// Package backup exports and restores Hatch application data as a ZIP archive.
package backup

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hatch/core/fsutil"
)

// Result describes a created backup archive.
type Result struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	NumFiles int    `json:"numFiles"`
}

var dataFiles = []string{"config.json", "scripts.json", "memos.json"}

func trees(hatchDir, skillsDir string, memoFilesDir []string) []struct{ prefix, dir string } {
	memoDir := filepath.Join(hatchDir, "memo-files")
	if len(memoFilesDir) > 0 && memoFilesDir[0] != "" {
		memoDir = memoFilesDir[0]
	}
	return []struct{ prefix, dir string }{
		{"skills/", skillsDir},
		{"memo-files/", memoDir},
		{"mcp-parked/", filepath.Join(hatchDir, "mcp-parked")},
	}
}

// Export writes a private archive of Hatch data, including optional custom memo attachments.
func Export(targetDir, skillsDir string, memoFilesDir ...string) (Result, error) {
	if strings.TrimSpace(targetDir) == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Result{}, err
		}
		targetDir = filepath.Join(home, "Desktop")
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return Result{}, err
	}
	hatchDir, err := fsutil.AppDataDir()
	if err != nil {
		return Result{}, err
	}
	stamp := time.Now().Format("20060102-150405")
	f, err := os.CreateTemp(targetDir, "hatch-backup-"+stamp+"-*.zip")
	if err != nil {
		return Result{}, err
	}
	completed := false
	defer func() {
		_ = f.Close()
		if !completed {
			_ = os.Remove(f.Name())
		}
	}()
	zw := zip.NewWriter(f)
	numFiles := 0
	addFile := func(src, name string) error {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o600)
		w, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, in); err != nil {
			return err
		}
		numFiles++
		return nil
	}

	for _, name := range dataFiles {
		if err := addFile(filepath.Join(hatchDir, name), name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Result{}, fmt.Errorf("backup %s: %w", name, err)
		}
	}
	for _, tree := range trees(hatchDir, skillsDir, memoFilesDir) {
		if tree.dir == "" {
			continue
		}
		err := filepath.WalkDir(tree.dir, func(path string, entry fs.DirEntry, err error) error {
			if path == tree.dir && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !entry.Type().IsRegular() || filepath.Clean(path) == filepath.Clean(f.Name()) {
				return nil
			}
			rel, err := filepath.Rel(tree.dir, path)
			if err != nil {
				return err
			}
			return addFile(path, tree.prefix+filepath.ToSlash(rel))
		})
		if err != nil {
			return Result{}, fmt.Errorf("backup %s: %w", tree.prefix, err)
		}
	}
	if err := zw.Close(); err != nil {
		return Result{}, err
	}
	info, err := f.Stat()
	if err != nil {
		return Result{}, err
	}
	if err := f.Close(); err != nil {
		return Result{}, err
	}
	completed = true
	return Result{Path: f.Name(), Size: info.Size(), NumFiles: numFiles}, nil
}

// Import restores known files to caller-selected data locations. Each file is
// replaced atomically. If a later entry fails, the count reports completed writes.
func Import(zipPath, skillsDir string, memoFilesDir ...string) (int, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	hatchDir, err := fsutil.AppDataDir()
	if err != nil {
		return 0, err
	}
	legacy := legacySkillsPrefix(r.File)
	roots := trees(hatchDir, skillsDir, memoFilesDir)

	restored := 0
	for _, f := range r.File {
		if !f.Mode().IsRegular() {
			continue
		}
		dst, root := "", hatchDir
		core := f.Name == "config.json" || f.Name == "scripts.json" || f.Name == "memos.json"
		if core {
			dst = filepath.Join(root, f.Name)
		} else {
			for _, tree := range roots {
				relative, ok := strings.CutPrefix(f.Name, tree.prefix)
				if !ok || tree.dir == "" {
					continue
				}
				if tree.prefix == "skills/" {
					relative = strings.TrimPrefix(relative, legacy)
				}
				root = tree.dir
				dst = filepath.Join(root, relative)
				break
			}
		}
		if dst == "" || !fsutil.IsPathInside(dst, root) || filepath.Clean(dst) == filepath.Clean(root) {
			continue
		}
		if err := ensureRestoreParent(root, dst); err != nil {
			return restored, fmt.Errorf("restore %s: %w", f.Name, err)
		}
		if core {
			if err := fsutil.BackupIfExists(dst); err != nil {
				return restored, fmt.Errorf("backup %s before restore: %w", f.Name, err)
			}
		}
		if err := writeZipEntry(f, dst); err != nil {
			return restored, fmt.Errorf("restore %s: %w", f.Name, err)
		}
		restored++
	}
	return restored, nil
}

// Resolve a configured root as the operator's chosen destination. Reject
// symlink components beneath it so an archive cannot write outside that root.
func ensureRestoreParent(root, dst string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	relative, err := filepath.Rel(root, dst)
	if err != nil {
		return err
	}
	current := root
	parts := strings.Split(relative, string(filepath.Separator))
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		last := i == len(parts)-1
		switch {
		case err == nil && info.Mode()&os.ModeSymlink != 0:
			return fmt.Errorf("symbolic link in destination: %s", current)
		case errors.Is(err, fs.ErrNotExist) && !last:
			if err := os.Mkdir(current, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return err
			}
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return err
		}
	}
	return nil
}

// legacySkillsPrefix detects zips from builds that nested skills one level too
// deep (skills/skills/<name>/…): every skills entry shares one top folder and
// none sits directly in it as SKILL.md. Returns "<folder>/" to strip, or "".
func legacySkillsPrefix(files []*zip.File) string {
	top, seen := "", false
	for _, f := range files {
		rest, ok := strings.CutPrefix(f.Name, "skills/")
		if !ok || f.FileInfo().IsDir() {
			continue
		}
		parts := strings.SplitN(rest, "/", 3)
		if len(parts) < 3 {
			return "" // skills/<name>/<file>: current layout
		}
		if seen && parts[0] != top {
			return ""
		}
		top, seen = parts[0], true
	}
	if !seen {
		return ""
	}
	return top + "/"
}

func writeZipEntry(f *zip.File, dst string) error {
	return fsutil.AtomicWrite(dst, 0o600, func(out io.Writer) error {
		in, err := f.Open()
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(out, in)
		return err
	})
}
