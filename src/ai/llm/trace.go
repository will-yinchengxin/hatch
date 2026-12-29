package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"hatch/core/fsutil"

	"golang.org/x/sys/unix"
)

// DefaultTraceRetainDays is used when config.AI.TraceRetainDays is 0.
const DefaultTraceRetainDays = 3

// TraceFileInfo summarizes one daily trace file.
type TraceFileInfo struct {
	Date  string `json:"date"`
	Count int    `json:"count"`
	Bytes int64  `json:"bytes"`
}

// TraceStorageInfo summarizes the trace directory for the data page.
type TraceStorageInfo struct {
	Dir         string          `json:"dir"`
	RetainDays  int             `json:"retainDays"`
	Files       []TraceFileInfo `json:"files"`
	TotalBytes  int64           `json:"totalBytes"`
	TotalTraces int             `json:"totalTraces"`
}

// DefaultTraceDir is ~/Library/Application Support/Hatch/traces.
func DefaultTraceDir() string {
	return fsutil.AppDataPath("traces")
}

func traceFilePath(dir, date string) string {
	return filepath.Join(dir, date+".jsonl")
}

// AppendTrace appends t to today's <dir>/<YYYY-MM-DD>.jsonl. Best-effort.
func AppendTrace(dir string, t Trace) error {
	disk.Lock()
	defer disk.Unlock()
	line, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if err := fsutil.CheckDirPath(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	date := time.Now().Format("2006-01-02")
	path := traceFilePath(dir, date)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return os.ErrInvalid
	}
	day := disk.days[path]
	if !day.matches(info) && info.Size() > 0 && dir != DefaultTraceDir() {
		if ok, err := traceHeader(f); err != nil {
			return err
		} else if !ok {
			return fmt.Errorf("refusing to append to non-Hatch file: %s", path)
		}
	}
	if err := f.Chmod(0600); err != nil {
		return err
	}
	if info.Size() == 0 && len(disk.days) < 128 {
		day = &traceDay{info: info, complete: true}
		disk.days[path] = day
	}
	n, err := f.Write(append(line, '\n'))
	after, statErr := f.Stat()
	if err != nil || statErr != nil || !day.matches(info) || !day.complete || after.Size() != info.Size()+int64(n) {
		delete(disk.days, path)
		return errors.Join(err, statErr)
	}
	day.info = after
	day.count++
	day.add(date, info.Size(), n-1, t)
	return nil
}

func validDate(stem string) bool {
	t, err := time.Parse("2006-01-02", stem)
	return err == nil && t.Format("2006-01-02") == stem
}

func isTrace(e os.DirEntry) bool {
	stem, ok := strings.CutSuffix(e.Name(), ".jsonl")
	return ok && validDate(stem) && e.Type().IsRegular()
}

// Require the full on-disk shape, including fields with zero values.
// A date or a generic {"id":...} record is not an ownership marker.
func traceHeader(f *os.File) (bool, error) {
	line, err := bufio.NewReader(io.LimitReader(f, 32<<20)).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return false, err
	}
	var t Trace
	var fields map[string]json.RawMessage
	if json.Unmarshal(line, &t) != nil || json.Unmarshal(line, &fields) != nil {
		return false, nil
	}
	for _, key := range []string{"id", "op", "at", "model", "url", "systemPrompt", "userPrompt", "rawResponse", "error", "durationMs"} {
		if len(fields[key]) == 0 || bytes.Equal(fields[key], []byte("null")) {
			return false, nil
		}
	}
	return true, nil
}

func PruneTraces(dir string, retainDays int) error {
	return removeTraces(dir, time.Now().AddDate(0, 0, -retainDays))
}

func ClearTraces(dir string) error { return removeTraces(dir, time.Time{}) }

func removeTraces(dir string, cutoff time.Time) error {
	disk.Lock()
	defer disk.Unlock()
	if err := fsutil.CheckDirPath(dir); err != nil {
		return err
	}
	root, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := root.ReadDir(-1)
	if err != nil {
		return err
	}
	var failures error
	for _, e := range entries {
		if !isTrace(e) {
			continue
		}
		date, _ := time.ParseInLocation("2006-01-02", strings.TrimSuffix(e.Name(), ".jsonl"), time.Local)
		if !cutoff.IsZero() && !date.Before(cutoff) {
			continue
		}
		name := e.Name()
		delete(disk.days, filepath.Join(dir, name))
		if err := removeTrace(root, name, dir != DefaultTraceDir()); err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = errors.Join(failures, fmt.Errorf("remove trace %s: %w", name, err))
		}
	}
	return failures
}

func removeTrace(root *os.File, name string, custom bool) error {
	fd := int(root.Fd())
	n, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(n), name)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	if custom {
		ok, err := traceHeader(f)
		if err != nil || !ok {
			return err
		}
	}
	var current unix.Stat_t
	if err := unix.Fstatat(fd, name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	orig := info.Sys().(*syscall.Stat_t)
	if current.Dev != orig.Dev || current.Ino != orig.Ino {
		return fmt.Errorf("trace identity changed")
	}
	return unix.Unlinkat(fd, name, 0)
}

// ReadTraces returns traces from the last retainDays daily files, newest first.
func ReadTraces(dir string, retainDays int) []Trace {
	if fsutil.CheckDirPath(dir) != nil {
		return nil
	}
	disk.Lock()
	defer disk.Unlock()
	var all []Trace
	for i := 0; i < retainDays; i++ {
		date := time.Now().AddDate(0, 0, -i).Format("2006-01-02")
		path := traceFilePath(dir, date)
		if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
			continue
		}
		f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			continue
		}
		if dir != DefaultTraceDir() {
			if ok, err := traceHeader(f); err != nil || !ok {
				f.Close()
				continue
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				f.Close()
				continue
			}
		}
		start := len(all)
		reader := bufio.NewReader(f)
		for {
			line, err := reader.ReadBytes('\n')
			var t Trace
			if json.Unmarshal(line, &t) == nil {
				all = append(all, t)
			}
			if err != nil {
				break
			}
		}
		f.Close()
		for i, j := start, len(all)-1; i < j; i, j = i+1, j-1 {
			all[i], all[j] = all[j], all[i]
		}
	}
	return all
}

// TraceStorage reports the size and count of every trace file in dir.
func TraceStorage(dir string, retainDays int) TraceStorageInfo {
	disk.Lock()
	defer disk.Unlock()
	info := TraceStorageInfo{Dir: dir, RetainDays: retainDays}
	if fsutil.CheckDirPath(dir) != nil {
		return info
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !isTrace(e) {
			continue
		}
		day, err := loadDay(dir, strings.TrimSuffix(e.Name(), ".jsonl"))
		if err != nil {
			continue
		}
		fi, count := day.info, day.count
		info.Files = append(info.Files, TraceFileInfo{
			Date:  strings.TrimSuffix(e.Name(), ".jsonl"),
			Count: count,
			Bytes: fi.Size(),
		})
		info.TotalBytes += fi.Size()
		info.TotalTraces += count
	}
	return info
}

// TraceWriter provides ordered backpressure. A barrier never overtakes a write.
// The zero value is ready to use; each app starts at most one worker.
type TraceWriter struct {
	mu             sync.Mutex
	jobs           chan func()
	stopping, done chan struct{}
	senders        sync.WaitGroup
	pending        atomic.Int64
	closed         bool
	// Accessed only by the writer goroutine.
	lastPruneDir, lastPruneDay string
	lastRetain                 int
}

func (w *TraceWriter) enqueue(ctx context.Context, job func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return os.ErrClosed
	}
	if w.jobs == nil {
		w.jobs = make(chan func(), 16)
		w.stopping = make(chan struct{})
		w.done = make(chan struct{})
		go func() {
			defer close(w.done)
			for task := range w.jobs {
				task()
			}
		}()
	}
	w.senders.Add(1)
	w.mu.Unlock()
	defer w.senders.Done()
	select {
	case w.jobs <- job:
		return nil
	case <-w.stopping:
		return os.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *TraceWriter) Pending() int64 { return w.pending.Load() }

func (w *TraceWriter) Append(ctx context.Context, dir string, t Trace, retain int) error {
	w.pending.Add(1)
	err := w.enqueue(ctx, func() {
		if err := AppendTrace(dir, t); err != nil {
			slog.Warn("trace write", "error", err, "unwritten", 1)
		}
		w.pending.Add(-1)
		day := time.Now().Format("2006-01-02")
		if w.lastPruneDir != dir || w.lastPruneDay != day || w.lastRetain != retain {
			if err := PruneTraces(dir, retain); err != nil {
				slog.Warn("trace prune", "error", err)
				return
			}
			w.lastPruneDir, w.lastPruneDay, w.lastRetain = dir, day, retain
		}
	})
	if err != nil {
		w.pending.Add(-1)
	}
	return err
}

func (w *TraceWriter) Flush(ctx context.Context) error {
	w.mu.Lock()
	idle, closed, worker := w.jobs == nil, w.closed, w.done
	w.mu.Unlock()
	if idle {
		return nil
	}
	if closed {
		return waitTrace(ctx, worker)
	}
	done := make(chan struct{})
	if err := w.enqueue(ctx, func() { close(done) }); err != nil {
		return err
	}
	return waitTrace(ctx, done)
}

// Clear must finish the barrier before removing any files. The app serializes
// new trace admissions with clear, independently of worker shutdown.
func (w *TraceWriter) Clear(ctx context.Context, dir string) error {
	if err := w.Flush(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return ClearTraces(dir)
}

func waitTrace(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close admission before waiting. The last sender releases the worker even
// when the shutdown caller has already reached its deadline.
func (w *TraceWriter) Close(ctx context.Context) error {
	w.mu.Lock()
	done := w.done
	if !w.closed {
		w.closed = true
		if done != nil {
			close(w.stopping)
			go func() { w.senders.Wait(); close(w.jobs) }()
		}
	}
	w.mu.Unlock()
	if done == nil {
		return nil
	}
	return waitTrace(ctx, done)
}

func (t Trace) PayloadBytes() int {
	return len(t.At) + len(t.Op) + len(t.Model) + len(t.URL) + len(t.SystemPrompt) + len(t.UserPrompt) + len(t.RawResponse) + len(t.Error)
}

type TraceEntry = Trace

type TraceSummary struct {
	ID         string `json:"id"`
	At         string `json:"at"`
	Op         string `json:"op"`
	Model      string `json:"model"`
	Failed     bool   `json:"failed"`
	DurationMs int64  `json:"durationMs"`
}

func (t Trace) LiveSummary() TraceSummary {
	return TraceSummary{"live:" + strconv.FormatInt(t.ID, 10), t.At, t.Op, t.Model, t.Error != "", t.DurationMs}
}

type TracePage struct {
	Items      []TraceSummary `json:"items"`
	HasMore    bool           `json:"hasMore"`
	NextCursor string         `json:"nextCursor"`
	TotalCount int            `json:"totalCount"`
}

type traceRow struct {
	summary TraceSummary
	offset  int64
	length  int
}
type traceDay struct {
	info     os.FileInfo
	rows     []traceRow
	count    int
	complete bool
}

var disk = struct {
	sync.Mutex
	days map[string]*traceDay
}{days: map[string]*traceDay{}}

func (d *traceDay) matches(fi os.FileInfo) bool {
	return d != nil && os.SameFile(d.info, fi) && fi.ModTime().Equal(d.info.ModTime()) && fi.Size() == d.info.Size()
}

func (d *traceDay) add(date string, offset int64, length int, t Trace) {
	// Legacy IDs restart at 1 each launch. Include file and position in public IDs.
	id := fmt.Sprintf("%s:%d:%d", date, offset, t.ID)
	d.rows = append(d.rows, traceRow{TraceSummary{id, t.At, t.Op, t.Model, t.Error != "", t.DurationMs}, offset, length})
}

// Caller holds disk. The index keeps offsets and summaries only.
func loadDay(dir, date string) (*traceDay, error) {
	if err := fsutil.CheckDirPath(dir); err != nil {
		return nil, err
	}
	path := traceFilePath(dir, date)
	fi, err := os.Lstat(path)
	if err != nil {
		delete(disk.days, path)
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		delete(disk.days, path)
		return nil, os.ErrInvalid
	}
	if day := disk.days[path]; day.matches(fi) {
		return day, nil
	}
	delete(disk.days, path)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if dir != DefaultTraceDir() {
		ok, err := traceHeader(f)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, os.ErrNotExist
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
	}
	day := &traceDay{info: fi, complete: true}
	reader := bufio.NewReader(io.LimitReader(f, fi.Size()))
	var offset int64
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			day.complete = line[len(line)-1] == '\n'
			if len(bytes.TrimSpace(line)) != 0 {
				day.count++
			}
			var head struct {
				ID                   int64
				At, Op, Model, Error string
				DurationMs           int64
			}
			if json.Unmarshal(line, &head) == nil {
				day.add(date, offset, len(line), Trace{ID: head.ID, At: head.At, Op: head.Op, Model: head.Model, Error: head.Error, DurationMs: head.DurationMs})
			}
			offset += int64(len(line))
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if offset != fi.Size() {
		return nil, io.ErrUnexpectedEOF
	}
	if len(disk.days) >= 128 {
		for k := range disk.days {
			delete(disk.days, k)
			break
		}
	}
	disk.days[path] = day
	return day, nil
}

func ReadTraceSummaries(dir string, retain, limit int, beforeID string) (TracePage, error) {
	disk.Lock()
	defer disk.Unlock()
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 500)
	page := TracePage{Items: []TraceSummary{}}
	now := time.Now()
	found := beforeID == ""
	for i := 0; i < retain; i++ {
		day, err := loadDay(dir, now.AddDate(0, 0, -i).Format("2006-01-02"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return TracePage{}, err
		}
		page.TotalCount += len(day.rows)
		for j := len(day.rows) - 1; j >= 0 && !page.HasMore; j-- {
			s := day.rows[j].summary
			if !found {
				found = s.ID == beforeID
				continue
			}
			if len(page.Items) == limit {
				page.HasMore = true
				page.NextCursor = page.Items[limit-1].ID
				break
			}
			page.Items = append(page.Items, s)
		}
	}
	if !found {
		return TracePage{}, os.ErrNotExist
	}
	return page, nil
}

func ReadTraceByID(dir string, retain int, id string) (*TraceEntry, error) {
	disk.Lock()
	defer disk.Unlock()
	// Live events precede offset assignment by the async writer. Resolve
	// an evicted live ID using only the retained daily metadata indexes.
	if sequence, live := strings.CutPrefix(id, "live:"); live {
		if _, err := strconv.ParseInt(sequence, 10, 64); err != nil {
			return nil, os.ErrInvalid
		}
		now := time.Now()
		for i := 0; i < retain && strings.HasPrefix(id, "live:"); i++ {
			day, err := loadDay(dir, now.AddDate(0, 0, -i).Format("2006-01-02"))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for j := len(day.rows) - 1; j >= 0; j-- {
				if strings.HasSuffix(day.rows[j].summary.ID, ":"+sequence) {
					id = day.rows[j].summary.ID
					break
				}
			}
		}
		if strings.HasPrefix(id, "live:") {
			return nil, os.ErrNotExist
		}
	}
	date, rest, _ := strings.Cut(id, ":")
	rawOffset, _, _ := strings.Cut(rest, ":")
	offset, err := strconv.ParseInt(rawOffset, 10, 64)
	if err != nil || offset < 0 {
		return nil, os.ErrInvalid
	}
	now := time.Now()
	if !validDate(date) || date > now.Format("2006-01-02") || date < now.AddDate(0, 0, 1-retain).Format("2006-01-02") {
		return nil, os.ErrInvalid
	}
	day, err := loadDay(dir, date)
	if err != nil {
		return nil, err
	}
	i := sort.Search(len(day.rows), func(i int) bool { return day.rows[i].offset >= offset })
	if i == len(day.rows) || day.rows[i].summary.ID != id {
		return nil, os.ErrNotExist
	}
	row := day.rows[i]
	f, err := os.OpenFile(traceFilePath(dir, date), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !day.matches(info) {
		return nil, os.ErrNotExist
	}
	var t Trace
	err = json.NewDecoder(io.NewSectionReader(f, row.offset, int64(row.length))).Decode(&t)
	if err != nil {
		return nil, err
	}
	return &t, nil
}
