package executor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"hatch/core/datadir"
	"hatch/core/fsutil"

	"golang.org/x/sys/unix"
)

// RunRecord is one archived script execution.
type RunRecord struct {
	ID         string    `json:"id"`     // basename-timestamp
	Script     string    `json:"script"` // absolute script path
	Name       string    `json:"name"`   // basename for grouping
	Args       []string  `json:"args"`
	StartedAt  time.Time `json:"startedAt"`
	EndedAt    time.Time `json:"endedAt"`
	ExitCode   int       `json:"exitCode"`
	DurationMs int64     `json:"durationMs"`
	StdoutTail string    `json:"stdoutTail"` // last ~50 lines for preview
	LogPath    string    `json:"logPath"`    // full log file path
}

// historyRoot returns the base directory for run-history archives.
func historyRoot() string {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "hatch-runs")
	}
	return filepath.Join(cfgDir, "Hatch", "runs")
}

func scriptHistoryDir(scriptPath string) string {
	base := filepath.Base(scriptPath)
	return filepath.Join(historyRoot(), base)
}

// runRecorder collects stdout/stderr to disk while a script runs.
type runRecorder struct {
	mu       sync.Mutex
	record   RunRecord
	file     *os.File
	tail     []string // last N stdout lines for preview
	maxTail  int
	writeErr error
}

func newRunRecorder(scriptPath string, args []string) (*runRecorder, error) {
	dir := scriptHistoryDir(scriptPath)
	if !fsutil.IsPathInside(dir, historyRoot()) {
		return nil, fmt.Errorf("invalid history directory")
	}
	for _, path := range []string{historyRoot(), dir} {
		if err := fsutil.PrivateDir(path); err != nil {
			return nil, err
		}
	}
	id := fmt.Sprintf("%s-%d", filepath.Base(scriptPath), time.Now().UnixNano())
	logPath := filepath.Join(dir, id+".log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	return &runRecorder{
		record: RunRecord{
			ID:        id,
			Script:    scriptPath,
			Name:      filepath.Base(scriptPath),
			Args:      args,
			StartedAt: time.Now(),
			LogPath:   logPath,
		},
		file:    f,
		maxTail: 50,
	}, nil
}

func (r *runRecorder) write(line, stream string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	prefix := "[out] "
	if stream == "stderr" {
		prefix = "[err] "
	}
	if r.writeErr == nil {
		_, r.writeErr = r.file.WriteString(prefix + line + "\n")
	}
	if stream == "stdout" {
		r.tail = append(r.tail, line)
		if len(r.tail) > r.maxTail {
			r.tail = r.tail[len(r.tail)-r.maxTail:]
		}
	}
}

func (r *runRecorder) finalize(exitCode int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record.EndedAt = time.Now()
	r.record.ExitCode = exitCode
	r.record.DurationMs = r.record.EndedAt.Sub(r.record.StartedAt).Milliseconds()
	r.record.StdoutTail = strings.Join(r.tail, "\n")
	logErr := errors.Join(r.writeErr, r.file.Sync(), r.file.Close())

	metaPath := strings.TrimSuffix(r.record.LogPath, ".log") + ".json"
	data, err := json.MarshalIndent(r.record, "", "  ")
	if err == nil {
		recent.Lock()
		defer recent.Unlock()
		err = fsutil.AtomicWriteFile(metaPath, data, 0600)
		if err == nil && recent.root == historyRoot() {
			item := indexRun(metaPath, r.record)
			i := sort.Search(len(recent.rows), func(i int) bool { return !recent.rows[i].record.StartedAt.After(item.record.StartedAt) })
			recent.rows = slices.Insert(recent.rows, i, item)
		}
	}
	return errors.Join(logErr, err)
}

func validComponent(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\\x00")
}

// Resolve every component relative to an open directory, including unlink.
func historyDir(script string) (*os.File, error) {
	base := filepath.Base(script)
	if !validComponent(base) {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenFile(historyRoot(), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return historyOpen(root, base, unix.O_DIRECTORY)
}

func historyOpen(d *os.File, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(int(d.Fd()), name, flags|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func historyFile(d *os.File, id, ext string) (*os.File, error) {
	if !validComponent(id) {
		return nil, os.ErrInvalid
	}
	f, err := historyOpen(d, id+ext, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		if err == nil {
			err = os.ErrInvalid
		}
		return nil, err
	}
	return f, nil
}

func openLog(script, id string) (*os.File, error) {
	if !validComponent(id) {
		return nil, os.ErrInvalid
	}
	dir, err := historyDir(script)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return historyFile(dir, id, ".log")
}

// ListRuns returns archived runs for a script, newest first.
func ListRuns(scriptPath string) ([]RunRecord, error) {
	dir, err := historyDir(scriptPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var out []RunRecord
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		f, err := historyFile(dir, strings.TrimSuffix(e.Name(), ".json"), ".json")
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			return nil, err
		}
		var r RunRecord
		if json.Unmarshal(data, &r) != nil {
			continue
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].StartedAt.After(out[j].StartedAt)
	})
	return out, nil
}

// GetRunLog returns the full log file contents for one run.
func GetRunLog(scriptPath, runID string) (string, error) {
	f, err := openLog(scriptPath, runID)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	return string(data), err
}

// DeleteRun preflights both siblings before unlinking either.
func DeleteRun(scriptPath, runID string) error {
	if !validComponent(runID) {
		return os.ErrInvalid
	}
	recent.Lock()
	defer recent.Unlock()
	dir, err := historyDir(scriptPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	var names []string
	for _, ext := range []string{".log", ".json"} {
		f, err := historyFile(dir, runID, ext)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		f.Close()
		names = append(names, runID+ext)
	}
	for _, name := range names {
		if err := unix.Unlinkat(int(dir.Fd()), name, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("delete %s: %w", name, err)
		}
	}
	forgetDeleted(map[string]bool{filepath.Join(scriptHistoryDir(scriptPath), runID+".json"): true})
	return nil
}

// PruneHistoryOlderThan removes records older than retainDays across all scripts.
// retainDays <= 0 means "no time-based pruning". Returns number of records removed.
func PruneHistoryOlderThan(retainDays int) int {
	if retainDays <= 0 {
		return 0
	}
	recent.Lock()
	defer recent.Unlock()
	cutoff := time.Now().AddDate(0, 0, -retainDays)
	root := historyRoot()
	subs, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	removed := 0
	deleted := map[string]bool{}
	defer forgetDeleted(deleted)
	for _, s := range subs {
		if !s.IsDir() {
			continue
		}
		full := filepath.Join(root, s.Name())
		entries, err := os.ReadDir(full)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			if fi.ModTime().Before(cutoff) {
				id := strings.TrimSuffix(e.Name(), ".json")
				path := filepath.Join(full, id+".json")
				if err := os.Remove(path); err == nil || os.IsNotExist(err) {
					deleted[path] = true
				}
				_ = os.Remove(filepath.Join(full, id+".log"))
				removed++
			}
		}
	}
	return removed
}

// HistoryRoot exposes the on-disk root for the data-dir dashboard.
func HistoryRoot() string { return historyRoot() }

// PruneAllHistory removes oldest records per script when over keepPerScript.
func PruneAllHistory(keepPerScript int) {
	recent.Lock()
	defer recent.Unlock()
	deleted := map[string]bool{}
	defer forgetDeleted(deleted)
	if keepPerScript < 0 {
		return
	}
	root := historyRoot()
	subs, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, s := range subs {
		if !s.IsDir() {
			continue
		}
		full := filepath.Join(root, s.Name())
		entries, err := os.ReadDir(full)
		if err != nil {
			continue
		}
		var metas []os.FileInfo
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
					metas = append(metas, info)
				}
			}
		}
		if len(metas) <= keepPerScript {
			continue
		}
		sort.Slice(metas, func(i, j int) bool {
			fi, fj := metas[i], metas[j]
			return fi.ModTime().Before(fj.ModTime())
		})
		for i := 0; i < len(metas)-keepPerScript; i++ {
			id := strings.TrimSuffix(metas[i].Name(), ".json")
			path := filepath.Join(full, id+".json")
			if err := os.Remove(path); err == nil || os.IsNotExist(err) {
				deleted[path] = true
			}
			_ = os.Remove(filepath.Join(full, id+".log"))
		}
	}
}

// Cache ordinary previews, but don't pin multi-megabyte long-line previews.
type recentRun struct {
	path   string
	record RunRecord
	info   os.FileInfo
	large  bool
}

var recent struct {
	sync.Mutex
	root    string
	rows    []recentRun
	rebuilt time.Time
}

func indexRun(path string, r RunRecord) recentRun {
	info, _ := os.Lstat(path)
	large := len(r.StdoutTail) > outputTailLimit
	if large {
		r.StdoutTail = ""
	}
	r.Args = slices.Clone(r.Args)
	return recentRun{path, r, info, large}
}

func forgetDeleted(paths map[string]bool) {
	if len(paths) > 0 {
		recent.rows = slices.DeleteFunc(recent.rows, func(r recentRun) bool { return paths[r.path] })
	}
}

func CleanHistory() string {
	recent.Lock()
	defer recent.Unlock()
	recent.root = ""
	recent.rows = nil
	return datadir.CleanRunHistory(historyRoot())
}

func readRecord(path string) (RunRecord, bool) {
	var r RunRecord
	data, err := os.ReadFile(path)
	ok := err == nil && json.Unmarshal(data, &r) == nil
	return r, ok
}

func rebuildRecent(root string) {
	recent.root = root
	recent.rows = nil
	recent.rebuilt = time.Now()
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.HasSuffix(path, ".json") {
			if r, ok := readRecord(path); ok {
				recent.rows = append(recent.rows, indexRun(path, r))
			}
		}
		return nil
	})
	sort.SliceStable(recent.rows, func(i, j int) bool { return recent.rows[i].record.StartedAt.After(recent.rows[j].record.StartedAt) })
}

// ListRecentRuns validates only the requested window. Periodic reconciliation
// discovers out-of-process additions; Hatch mutations update the index directly.
func ListRecentRuns(limit int) []RunRecord {
	recent.Lock()
	defer recent.Unlock()
	root := historyRoot()
	if recent.root != root || time.Since(recent.rebuilt) > time.Minute {
		rebuildRecent(root)
	}
	for attempt := 0; attempt < 2; attempt++ {
		n := len(recent.rows)
		if limit > 0 {
			n = min(limit, n)
		}
		if n == 0 {
			return nil
		}
		out := make([]RunRecord, 0, n)
		changed := false
		for _, item := range recent.rows {
			info, err := os.Lstat(item.path)
			if err != nil || item.info == nil || !os.SameFile(info, item.info) || info.Size() != item.info.Size() || !info.ModTime().Equal(item.info.ModTime()) {
				changed = true
				if attempt == 0 {
					break
				}
				continue
			}
			r := item.record
			if item.large {
				var ok bool
				r, ok = readRecord(item.path)
				if !ok {
					continue
				}
			} else {
				r.Args = slices.Clone(r.Args)
			}
			out = append(out, r)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
		if !changed || attempt == 1 {
			return out
		}
		rebuildRecent(root)
	}
	return nil
}

type LogChunk struct {
	Content    string `json:"content"`
	NextOffset int64  `json:"nextOffset"`
	TotalSize  int64  `json:"totalSize"`
	EOF        bool   `json:"eof"`
}

// Offsets are byte positions. A tiny limit may expand to one complete rune.
func GetRunLogChunk(scriptPath, runID string, offset int64, limit int) (LogChunk, error) {
	var c LogChunk
	if offset < 0 {
		return c, os.ErrInvalid
	}
	if limit <= 0 {
		limit = 64 << 10
	}
	limit = min(limit, 256<<10)
	f, err := openLog(scriptPath, runID)
	if err != nil {
		return c, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return c, err
	}
	c.TotalSize = fi.Size()
	offset = min(offset, c.TotalSize)
	buf := make([]byte, min(int64(max(limit, utf8.UTFMax)), c.TotalSize-offset))
	n, err := f.ReadAt(buf, offset)
	if err != nil && err != io.EOF {
		return c, err
	}
	buf = buf[:n]
	if n > limit {
		_, size := utf8.DecodeRune(buf)
		n = max(limit, size)
	}
	if offset+int64(n) < c.TotalSize {
		for i := n - 1; i >= 0 && i >= n-utf8.UTFMax; i-- {
			if utf8.RuneStart(buf[i]) {
				if i > 0 && !utf8.FullRune(buf[i:n]) {
					n = i
				}
				break
			}
		}
	}
	c.Content = string(buf[:n])
	c.NextOffset = offset + int64(n)
	c.EOF = c.NextOffset >= c.TotalSize || err == io.EOF
	return c, nil
}
