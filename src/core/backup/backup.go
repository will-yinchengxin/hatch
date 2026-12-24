// Package backup exports and restores Hatch application data as a ZIP archive.
package backup

import (
	"archive/zip"
	"bytes"
	"encoding/json"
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
			if entry.IsDir() && (strings.HasPrefix(entry.Name(), ".hatch-restore-") || strings.HasPrefix(entry.Name(), ".hatch-delete-")) {
				return filepath.SkipDir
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

// Import keeps the standalone restore API, including legacy layout support.
func Import(zipPath, skillsDir string, memoFilesDir ...string) (int, error) {
	plan, err := Prepare(zipPath, skillsDir, memoFilesDir...)
	if err != nil {
		return 0, err
	}
	defer plan.Close()
	result, err := plan.Commit()
	return result.Count, err
}

const (
	maxEntries    = 20000
	maxFileBytes  = 512 << 20
	maxTotalBytes = 2 << 30
)

// CheckZIP validates all declarations before extracting anything. The stream
// limit below independently enforces each declared length and checks CRCs.
func CheckZIP(files []*zip.File) error {
	if len(files) > maxEntries {
		return fmt.Errorf("ZIP exceeds %d entries", maxEntries)
	}
	remaining := uint64(maxTotalBytes)
	for _, f := range files {
		if f.UncompressedSize64 > maxFileBytes || f.UncompressedSize64 > remaining {
			return fmt.Errorf("ZIP decompression limit exceeded at %q", f.Name)
		}
		remaining -= f.UncompressedSize64
	}
	return nil
}

type stagedFile struct {
	root, dst, temp string
	core            bool
}

type Prepared struct {
	root  string
	dirs  map[string]string
	files []stagedFile
}

func (p *Prepared) Close() {
	for _, dir := range p.dirs {
		_ = os.RemoveAll(dir)
	}
}

// Prepare puts temporary siblings on each destination volume. No client
// configuration or attachment is replaced while decompressing.
func Prepare(zipPath, skillsDir string, memoFilesDir ...string) (*Prepared, error) {
	hatchDir, err := fsutil.AppDataDir()
	if err != nil {
		return nil, err
	}
	return prepare(zipPath, hatchDir, skillsDir, memoFilesDir, false)
}

// PrepareTree stages a plain directory archive such as a VPN backup.
func PrepareTree(zipPath, dir string) (*Prepared, error) {
	return prepare(zipPath, dir, "", nil, true)
}

func prepare(zipPath, hatchDir, skillsDir string, memoFilesDir []string, plain bool) (*Prepared, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if err := CheckZIP(r.File); err != nil {
		return nil, err
	}
	p := &Prepared{root: hatchDir, dirs: map[string]string{}}
	complete := false
	defer func() {
		if !complete {
			p.Close()
		}
	}()
	legacy := legacySkillsPrefix(r.File)
	roots := trees(hatchDir, skillsDir, memoFilesDir)
	seen := map[string]bool{}
	for _, f := range r.File {
		if !f.Mode().IsRegular() || !fs.ValidPath(f.Name) || strings.ContainsAny(f.Name, "\\\x00") {
			continue
		}
		dst, root := "", hatchDir
		core := !plain && (f.Name == "config.json" || f.Name == "memos.json" || f.Name == "scripts.json")
		if core || plain {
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
		if dst == "" || !fsutil.IsPathInside(dst, root) {
			continue
		}
		if seen[dst] {
			return nil, fmt.Errorf("duplicate ZIP destination %q", dst)
		}
		seen[dst] = true
		if p.dirs[root] == "" {
			if err := os.MkdirAll(root, 0700); err != nil {
				return nil, err
			}
			dir, err := os.MkdirTemp(root, ".hatch-restore-*")
			if err != nil {
				return nil, err
			}
			p.dirs[root] = dir
		}
		tmp := filepath.Join(p.dirs[root], fmt.Sprint(len(p.files)))
		if err := checkRestoreParent(root, dst, false); err != nil {
			return nil, fmt.Errorf("restore %s: %w", dst, err)
		}
		if err := writeZipEntry(f, tmp); err != nil {
			return nil, fmt.Errorf("extract %s: %w", f.Name, err)
		}
		if core {
			b, err := os.ReadFile(tmp)
			if err != nil {
				return nil, err
			}
			if !json.Valid(b) || bytes.TrimSpace(b)[0] != '{' {
				return nil, fmt.Errorf("invalid %s", f.Name)
			}
		}
		p.files = append(p.files, stagedFile{root, dst, tmp, core})
	}
	complete = true
	return p, nil
}

// Validate checks the application's concrete JSON types before lock acquisition.
func (p *Prepared) Validate(name string, model any) error {
	for _, f := range p.files {
		if f.core && filepath.Base(f.dst) == name {
			b, err := os.ReadFile(f.temp)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(b, model); err != nil {
				return fmt.Errorf("invalid %s: %w", name, err)
			}
		}
	}
	return nil
}

func (p *Prepared) Empty() bool { return len(p.files) == 0 }

func (p *Prepared) Has(name string) bool {
	for _, f := range p.files {
		if f.core && filepath.Base(f.dst) == name {
			return true
		}
	}
	return false
}

// StageJSON also supports adding the safety overrides to scripts-only imports.
func (p *Prepared) StageJSON(name string, model any) error {
	if name != "config.json" && name != "scripts.json" && name != "memos.json" {
		return os.ErrInvalid
	}
	data, err := json.MarshalIndent(model, "", "  ")
	if err != nil {
		return err
	}
	for _, f := range p.files {
		if f.core && filepath.Base(f.dst) == name {
			return fsutil.AtomicWriteFile(f.temp, data, 0600)
		}
	}
	if name != "config.json" {
		return os.ErrNotExist
	}
	dir := p.dirs[p.root]
	if dir == "" {
		return os.ErrInvalid
	}
	dst := filepath.Join(p.root, name)
	for _, f := range p.files {
		if f.dst == dst {
			return fmt.Errorf("duplicate ZIP destination %s", dst)
		}
	}
	temp := filepath.Join(dir, "config-staged")
	if err := fsutil.AtomicWriteFile(temp, data, 0600); err != nil {
		return err
	}
	p.files = append(p.files, stagedFile{p.root, dst, temp, true})
	return nil
}

// Hatch replaces private JSON files by rename. Linking the old inode
// avoids copying a potentially large memo database under the application lock.
func backupCore(path string) error {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode().IsRegular() && st.Mode().Perm() == 0600 {
		dst := path + ".hatch-backup-" + time.Now().Format("20060102-150405.000000000")
		if err := os.Link(path, dst); err == nil {
			return nil
		}
	}
	return fsutil.BackupIfExists(path)
}

type CommitState int

const (
	RolledBack CommitState = iota
	Committed
	RecoveryRequired
)

type CommitResult struct {
	State CommitState
	Count int
}

func (p *Prepared) Commit() (CommitResult, error) { return p.CommitChecked(nil) }

// CommitChecked keeps all undo links until the caller can load every store.
// An unsuccessful rollback leaves the staging directories intact for recovery.
func (p *Prepared) CommitChecked(check func() error) (CommitResult, error) {
	for _, f := range p.files {
		if err := checkRestoreParent(f.root, f.dst, true); err != nil {
			return CommitResult{}, fmt.Errorf("restore %s: %w", f.dst, err)
		}
		if f.core {
			if err := backupCore(f.dst); err != nil {
				return CommitResult{}, err
			}
		}
	}
	var done []stagedFile
	rollback := func(cause error) (CommitResult, error) {
		result := CommitResult{State: RolledBack}
		for i := len(done) - 1; i >= 0; i-- {
			prev := done[i]
			var err error
			if prev.temp == "" {
				err = os.Remove(prev.dst)
			} else {
				err = os.Rename(prev.temp, prev.dst)
			}
			if err != nil {
				result.State = RecoveryRequired
				result.Count++
				cause = errors.Join(cause, fmt.Errorf("rollback %s (recovery %s): %w", prev.dst, p.dirs[prev.root], err))
			}
		}
		if result.State == RecoveryRequired {
			p.dirs = nil
		}
		return result, cause
	}
	for _, f := range p.files {
		old := f.temp + ".old"
		err := os.Link(f.dst, old)
		if os.IsNotExist(err) {
			old = ""
			err = nil
		}
		if err == nil {
			err = os.Rename(f.temp, f.dst)
		}
		if err != nil {
			return rollback(err)
		}
		f.temp = old
		done = append(done, f)
	}
	if check != nil {
		if err := check(); err != nil {
			return rollback(err)
		}
	}
	return CommitResult{State: Committed, Count: len(done)}, nil
}

// Resolve a configured root as the operator's chosen destination. Reject
// symlink components beneath it so an archive cannot write outside that root.
func checkRestoreParent(root, dst string, create bool) error {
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
		case err == nil && last && !info.Mode().IsRegular():
			return fmt.Errorf("unsafe restore target %s", current)
		case err == nil && info.Mode()&os.ModeSymlink != 0:
			return fmt.Errorf("symbolic link in destination: %s", current)
		case err == nil && !last && !info.IsDir():
			return fmt.Errorf("invalid parent %s", current)
		case errors.Is(err, fs.ErrNotExist) && !last:
			if !create {
				return nil
			}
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
		n, err := io.Copy(out, io.LimitReader(in, int64(f.UncompressedSize64)+1))
		if err == nil && uint64(n) != f.UncompressedSize64 {
			return fmt.Errorf("ZIP entry size mismatch")
		}
		return err
	})
}
