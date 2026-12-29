package executor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestBatchedRunArchiveAndOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "burst.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n/usr/bin/awk 'BEGIN {for(i=0;i<10000;i++) print i}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	batches, lines := 0, 0
	done, stopped := false, false
	var archive strings.Builder
	em := NewBatchedEmitter(path, func(name string, payload any) {
		switch name {
		case EventLogs:
			rows := payload.([]LogEvent)
			batches++
			if done || len(rows) > 128 || len(rows) == 0 {
				t.Error("invalid batch", len(rows))
			}
			for _, row := range rows {
				if row.ID != "burst" || row.ScriptPath != path || row.Stream != "stdout" {
					t.Error("wrong routing")
				}
				if lines > 0 && row.Line != fmt.Sprint(lines-1) {
					t.Errorf("row %d = %q", lines, row.Line)
				}
				lines++
				archive.WriteString("[out] " + row.Line + "\n")
			}
		case EventDone:
			if lines != 10001 || done || payload.(DoneEvent).ExitCode != 0 {
				t.Error("early completion", lines)
			}
			done = true
		case EventStatus:
			if payload.(StatusEvent).Status == "stopped" {
				stopped = done
			}
		default:
			t.Error("unexpected event", name)
		}
	})
	res, err := RunOneshot("burst", path, nil, em)
	if err != nil || res.ExitCode != 0 || !stopped || batches > 500 {
		t.Fatal(res, err, stopped, batches)
	}
	records, err := ListRuns(path)
	if err != nil || len(records) != 1 {
		t.Fatal(err, len(records))
	}
	log, err := GetRunLog(path, records[0].ID)
	if err != nil || log != archive.String() {
		t.Fatal("archive differs from bridge", len(log), archive.Len(), err)
	}
	if strings.Count(records[0].StdoutTail, "\n") != 49 {
		t.Fatal("preview line limit")
	}
	t.Logf("%d lines including command, %d batches, %.2f%% reduction, archive %d bytes", lines, batches, 100-100*float64(batches)/10000, len(log))
}

func TestBatchThresholdsAndStatusFlush(t *testing.T) {
	events := make(chan string, 8)
	em := NewBatchedEmitter("/s", func(event string, _ any) { events <- event })
	em.Log("s", "timer", "stdout")
	select {
	case ev := <-events:
		if ev != EventLogs {
			t.Fatal(ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timer missed")
	}
	em.Log("s", strings.Repeat("x", 64<<10), "stderr")
	select {
	case ev := <-events:
		if ev != EventLogs {
			t.Fatal(ev)
		}
	default:
		t.Fatal("64 KiB did not flush synchronously")
	}
	em.Log("s", "tail", "stdout")
	em.Status("s", "stopped")
	if len(events) != 2 || <-events != EventLogs || <-events != EventStatus {
		t.Fatal("status overtook tail")
	}
}

func TestActionDrainsLargeOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "action.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n/usr/bin/awk 'BEGIN{for(i=0;i<100000;i++)print \"long output\"}' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var size int
	omitted := false
	sm := NewServiceManager(path, "", NewEmitter(func(_ string, payload any) {
		if e, ok := payload.(LogEvent); ok {
			size += len(e.Line)
			omitted = omitted || strings.Contains(e.Line, "省略")
		}
	}))
	if err := sm.RunAction("status", nil); err != nil || !omitted || size > outputTailLimit+1024 {
		t.Fatal(err, omitted, size)
	}
}

func TestHistoryRefreshMergesMutations(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	makeRun := func() RunRecord {
		r, err := newRunRecorder("/s", []string{"verify"})
		if err != nil {
			t.Fatal(err)
		}
		long := strings.Repeat("中文😀", 8192)
		r.write(long, "stdout")
		if err := r.finalize(0); err != nil {
			t.Fatal(err)
		}
		tail := r.record.StdoutTail
		if !strings.HasSuffix(long, tail) || !utf8.ValidString(tail) || len(tail) > 16384 || len(tail) < 16381 {
			t.Fatal("bad UTF-8 preview", len(tail))
		}
		return r.record
	}
	old := makeRun()
	scanned, resume, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		refreshRecent(historyRoot(), true, func(root string) []recentRun {
			rows := scanRecent(root)
			close(scanned)
			<-resume
			return rows
		})
	}()
	<-scanned
	if !recent.TryLock() {
		close(resume)
		t.Fatal("walk held index lock")
	}
	recent.Unlock()
	if err := DeleteRun("/s", old.ID); err != nil {
		t.Fatal(err)
	}
	newest := makeRun()
	close(resume)
	<-finished
	rows := ListRecentRuns(20)
	if len(rows) != 1 || rows[0].ID != newest.ID || rows[0].StdoutTail != "" || rows[0].Args[0] != "verify" {
		t.Fatal("wrong snapshot", rows)
	}
	oldTime := time.Now().AddDate(0, 0, -10)
	meta := strings.TrimSuffix(newest.LogPath, ".log") + ".json"
	if err := os.Chtimes(meta, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	makeRun()
	last := makeRun()
	if count := PruneHistory(3, 1); count != 2 {
		t.Fatal("prune", count)
	}
	if rows := ListRecentRuns(0); len(rows) != 1 || rows[0].ID != last.ID {
		t.Fatal("retention", rows)
	}
}

func TestLegacyPreviewAndOversizedBatchUTF8(t *testing.T) {
	long := strings.Repeat("汉字😀", 16000)
	lines := strings.Repeat("\nx", 49)
	got := boundedPreview("old\n" + long + lines)
	if !utf8.ValidString(got) || len(got) > previewBytes || !strings.HasSuffix(long+lines, got) || strings.Count(got, "\n") != 49 {
		t.Fatal("invalid legacy preview")
	}
	if trimmed := boundedPreview(strings.Repeat("line\n", 80) + "end"); strings.Count(trimmed, "\n") != 49 {
		t.Fatal("legacy line limit")
	}
	var out strings.Builder
	em := NewBatchedEmitter("test", func(event string, payload any) {
		if event == EventLogs {
			n := 0
			for _, entry := range payload.([]LogEvent) {
				n += len(entry.Line)
				if !utf8.ValidString(entry.Line) {
					t.Error("broken rune")
				}
				out.WriteString(entry.Line)
			}
			if n > batchBytes {
				t.Error("batch too large", n)
			}
		}
	})
	em.Log("test", long, "stdout")
	em.Done("test", 0)
	if out.String() != long {
		t.Fatal("lost oversized log data")
	}
}

func TestRunActionFlushesBeforeReturn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "action.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho output-$1\n[ \"$1\" != fail ]\n"), 0700); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 16)
	em := NewBatchedEmitter(path, func(event string, payload any) {
		if event == EventLogs {
			for _, row := range payload.([]LogEvent) {
				lines <- row.Line
			}
		}
	})
	sm := NewServiceManager(path, "", em)
	for _, action := range []string{"status", "reload", "stop", "fail"} {
		if err := sm.RunAction(action, nil); (err != nil) != (action == "fail") {
			t.Fatal(action, err)
		}
		lines <- "returned"
		if header := <-lines; !strings.HasPrefix(header, "[hatch] command: ") {
			t.Fatal("missing command before return", header)
		}
		if got := <-lines; got != "output-"+action || <-lines != "returned" {
			t.Fatal("late output", action, got)
		}
	}
}
