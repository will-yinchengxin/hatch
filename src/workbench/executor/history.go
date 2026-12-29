package executor

import (
	"bufio"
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

const (
	previewBytes = 16 << 10
	previewLines = 50
)

// Legacy metadata may contain multi-megabyte previews. Bound those on
// read too, without retaining the old backing string or rewriting the file.
func boundedPreview(s string) string {
	start := max(0, len(s)-previewBytes)
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	lines := 1
	for i := len(s) - 1; i >= start; i-- {
		if s[i] == '\n' {
			lines++
			if lines > previewLines {
				start = i + 1
				break
			}
		}
	}
	if start == 0 {
		return s
	}
	return strings.Clone(s[start:])
}

// Serialize filesystem mutations independently from the read-side index.
var archiveMu sync.Mutex

// runRecorder collects stdout/stderr to disk while a script runs.
type runRecorder struct {
	mu        sync.Mutex
	record    RunRecord
	file      *os.File
	tail      []string // last N stdout lines for preview
	writer    *bufio.Writer
	tailBytes int
	writeErr  error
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
		file:   f,
		writer: bufio.NewWriterSize(f, 32<<10),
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
		_, r.writeErr = r.writer.WriteString(prefix + line + "\n")
	}
	if stream == "stdout" {
		line = strings.ToValidUTF8(line, "�")
		r.tail = append(r.tail, line)
		r.tailBytes += len(line) + 1
		for len(r.tail) > previewLines || r.tailBytes > previewBytes+1 {
			excess := r.tailBytes - (previewBytes + 1)
			first := r.tail[0]
			if len(r.tail) <= previewLines && excess <= len(first) {
				for excess < len(first) && !utf8.RuneStart(first[excess]) {
					excess++
				}
				r.tail[0] = strings.Clone(first[excess:])
				r.tailBytes -= excess
				break
			}
			r.tailBytes -= len(first) + 1
			r.tail[0] = ""
			r.tail = r.tail[1:]
		}
	}
}

func (r *runRecorder) finalize(exitCode int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record.EndedAt = time.Now()
	r.record.ExitCode = exitCode
	r.record.DurationMs = r.record.EndedAt.Sub(r.record.StartedAt).Milliseconds()
	r.record.StdoutTail = boundedPreview(strings.Join(r.tail, "\n"))
	logErr := errors.Join(r.writeErr, r.writer.Flush(), r.file.Sync(), r.file.Close())

	metaPath := strings.TrimSuffix(r.record.LogPath, ".log") + ".json"
	data, err := json.MarshalIndent(r.record, "", "  ")
	if err == nil {
		archiveMu.Lock()
		defer archiveMu.Unlock()
		err = fsutil.AtomicWriteFile(metaPath, data, 0600)
		if err == nil {
			item := indexRun(metaPath, r.record)
			root := historyRoot()
			recent.Lock()
			if recent.root == root {
				insertRecent(item)
			}
			if recent.changes != nil {
				recent.changes[metaPath] = item
			}
			recent.Unlock()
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
		r.StdoutTail = boundedPreview(r.StdoutTail)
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
	archiveMu.Lock()
	defer archiveMu.Unlock()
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

// HistoryRoot exposes the on-disk root for the data-dir dashboard.
func HistoryRoot() string { return historyRoot() }

func PruneHistoryOlderThan(days int) int { return PruneHistory(days, -1) }
func PruneAllHistory(keep int)           { PruneHistory(0, keep) }

// PruneHistory reads each directory once. Expired records never count
// against the number of surviving runs to keep.
func PruneHistory(days, keep int) int {
	if days <= 0 && keep < 0 {
		return 0
	}
	root := historyRoot()
	subs, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	candidates := make(map[string]os.FileInfo)
	for _, sub := range subs {
		if !sub.IsDir() {
			continue
		}
		dir := filepath.Join(root, sub.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var survivors []os.FileInfo
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if days > 0 && info.ModTime().Before(cutoff) {
				candidates[filepath.Join(dir, e.Name())] = info
			} else if keep >= 0 {
				survivors = append(survivors, info)
			}
		}
		if keep >= 0 && len(survivors) > keep {
			sort.SliceStable(survivors, func(i, j int) bool { return survivors[i].ModTime().Before(survivors[j].ModTime()) })
			for _, item := range survivors[:len(survivors)-keep] {
				candidates[filepath.Join(dir, item.Name())] = item
			}
		}
	}
	// Only the unlink and index commit compete with finalizing a new run.
	// Revalidate candidates after the unlocked directory walk.
	archiveMu.Lock()
	defer archiveMu.Unlock()
	deleted := map[string]bool{}
	for path, original := range candidates {
		info, err := os.Lstat(path)
		if err != nil || !os.SameFile(info, original) || !info.ModTime().Equal(original.ModTime()) {
			continue
		}
		if err := os.Remove(path); err == nil {
			deleted[path] = true
			_ = os.Remove(strings.TrimSuffix(path, ".json") + ".log")
		}
	}
	forgetDeleted(deleted)
	return len(deleted)
}

type recentRun struct {
	path   string
	record RunRecord
	info   os.FileInfo
}

var recent struct {
	sync.Mutex
	rebuild sync.Mutex
	root    string
	rows    []recentRun
	rebuilt time.Time
	// Present only during a walk. Zero values are deletion tombstones.
	changes map[string]recentRun
	cleared bool
}

func indexRun(path string, r RunRecord) recentRun {
	info, _ := os.Lstat(path)
	r.StdoutTail = ""
	r.Args = slices.Clone(r.Args)
	return recentRun{path, r, info}
}

func insertRecent(item recentRun) {
	i := sort.Search(len(recent.rows), func(i int) bool { return !recent.rows[i].record.StartedAt.After(item.record.StartedAt) })
	recent.rows = slices.Insert(recent.rows, i, item)
}

func forgetDeleted(paths map[string]bool) {
	if len(paths) == 0 {
		return
	}
	recent.Lock()
	defer recent.Unlock()
	if recent.changes != nil {
		for path := range paths {
			recent.changes[path] = recentRun{}
		}
	}
	recent.rows = slices.DeleteFunc(recent.rows, func(r recentRun) bool { return paths[r.path] })
}

func CleanHistory() string {
	archiveMu.Lock()
	defer archiveMu.Unlock()
	result := datadir.CleanRunHistory(historyRoot())
	recent.Lock()
	recent.root = ""
	recent.rows = nil
	if recent.changes != nil {
		recent.cleared = true
		clear(recent.changes)
	}
	recent.Unlock()
	return result
}

func scanRecent(root string) []recentRun {
	var rows []recentRun
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.HasSuffix(path, ".json") {
			f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if err != nil {
				return nil
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
			var r RunRecord
			if json.NewDecoder(f).Decode(&r) == nil {
				r.StdoutTail = ""
				rows = append(rows, recentRun{path, r, info})
			}
		}
		return nil
	})
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].record.StartedAt.After(rows[j].record.StartedAt) })
	return rows
}

func refreshRecent(root string, force bool, scan func(string) []recentRun) {
	recent.rebuild.Lock()
	defer recent.rebuild.Unlock()
	recent.Lock()
	if !force && recent.root == root && time.Since(recent.rebuilt) < time.Minute {
		recent.Unlock()
		return
	}
	recent.changes = make(map[string]recentRun)
	recent.cleared = false
	recent.Unlock()

	rows := scan(root)

	recent.Lock()
	defer recent.Unlock()
	if recent.cleared {
		rows = nil
	}
	if len(recent.changes) > 0 {
		rows = slices.DeleteFunc(rows, func(row recentRun) bool { _, ok := recent.changes[row.path]; return ok })
	}
	recent.root, recent.rows, recent.rebuilt = root, rows, time.Now()
	for _, item := range recent.changes {
		if item.path != "" {
			insertRecent(item)
		}
	}
	recent.changes = nil
}

// ListRecentRuns returns detached summaries. Validate the requested window
// outside the lock and reconcile external changes at most once per read.
func ListRecentRuns(limit int) []RunRecord {
	root := historyRoot()
	for attempt := 0; attempt < 2; attempt++ {
		refreshRecent(root, attempt > 0, scanRecent)
		recent.Lock()
		n := len(recent.rows)
		if limit > 0 {
			n = min(n, limit)
		}
		rows := slices.Clone(recent.rows[:n])
		recent.Unlock()
		var out []RunRecord
		changed := false
		for _, item := range rows {
			info, err := os.Lstat(item.path)
			if err != nil || item.info == nil || !os.SameFile(info, item.info) || info.Size() != item.info.Size() || !info.ModTime().Equal(item.info.ModTime()) {
				changed = true
				if attempt == 0 {
					break
				}
				continue
			}
			r := item.record
			r.Args = slices.Clone(r.Args)
			out = append(out, r)
		}
		if !changed || attempt == 1 {
			return out
		}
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
