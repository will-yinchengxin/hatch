package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hatch/core/config"
)

func TestChatHTTPResponses(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		length string
		want   string
	}{
		{"success", 200, `{"choices":[{"message":{"content":" ok "}}]}`, "", ""},
		{"http error", 429, "rate limited", "", "HTTP 429"},
		{"blank", 200, "", "", "空响应"},
		{"malformed", 200, "{", "", "解析 AI 响应失败"},
		{"missing choices", 200, `{"choices":[]}`, "", "AI 返回为空"},
		{"incomplete body", 200, `{"choices":[{"message":{"content":"ok"}}]}`, "1000", "读取 AI 响应失败"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				if tc.length != "" {
					w.Header().Set("Content-Length", tc.length)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			ai := config.AIConfig{Enabled: true, BaseURL: server.URL + "/v1/", APIKey: "test-key", Model: "test"}
			got, trace, err := Chat(context.Background(), "test", ai, "system", "user")
			if trace.At == "" || trace.RawResponse != tc.body || trace.Op != "test" {
				t.Fatalf("trace doesn't describe the response: %+v", trace)
			}
			if tc.want == "" {
				if err != nil || got != "ok" || trace.Error != "" {
					t.Fatalf("content=%q, trace error=%q, err=%v", got, trace.Error, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || got != "" || trace.Error == "" {
				t.Fatalf("content=%q, trace error=%q, err=%v, want error %s", got, trace.Error, err, tc.want)
			}
		})
	}
}

func TestExtractJSONObject(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"  ```json\n{\"x\":{\"y\":1}}\n``` ", `{"x":{"y":1}}`},
		{`Prose before {"x":1} and after`, `{"x":1}`},
		{"  no JSON  ", "no JSON"},
	} {
		if got := ExtractJSONObject(tc.input); got != tc.want {
			t.Errorf("ExtractJSONObject(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestStripFence(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"  ```sh\n echo hi\n``` ", "echo hi"},
		{"```\nvalue\n```", "value"},
		{"  plain  ", "plain"},
	} {
		if got := StripFence(tc.input, "```sh", "```"); got != tc.want {
			t.Errorf("StripFence(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestTraceIsolationAndPrivateModes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "traces")
	AppendTrace(dir, Trace{})
	today := traceFilePath(dir, time.Now().Format("2006-01-02"))
	for p, mode := range map[string]os.FileMode{dir: 0700, today: 0600} {
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != mode {
			t.Fatalf("%s: %v %v", p, st, err)
		}
	}
	old := traceFilePath(dir, "2000-01-01")
	other := filepath.Join(dir, "other.jsonl")
	link := traceFilePath(dir, "2000-01-02")
	folder := traceFilePath(dir, "2000-01-03")
	for _, p := range []string{other, old} {
		if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(today)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	PruneTraces(dir, 3)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old trace not pruned")
	}
	if _, err := os.Stat(today); err != nil {
		t.Fatal(err)
	}
	ClearTraces(dir)
	if _, err := os.Stat(today); !os.IsNotExist(err) {
		t.Fatal("today not cleared")
	}
	for _, p := range []string{other, link, folder} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTraceWriterBarrierAndStats(t *testing.T) {
	dir := t.TempDir()
	var w TraceWriter
	defer w.Close(context.Background())
	gate := make(chan struct{})
	if err := w.enqueue(context.Background(), func() { <-gate }); err != nil {
		t.Fatal(err)
	}
	w.Append(context.Background(), dir, Trace{ID: 1, Op: "before"}, 3)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.Flush(ctx); err == nil {
		t.Fatal("blocked writer ignored timeout")
	}
	close(gate)
	if err := w.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if info := TraceStorage(dir, 3); info.TotalTraces != 1 {
		t.Fatal(info)
	}
	path := traceFilePath(dir, time.Now().Format("2006-01-02"))
	day := disk.days[path]
	AppendTrace(dir, Trace{ID: 1, Op: "after"})
	if info := TraceStorage(dir, 3); info.TotalTraces != 2 || day != disk.days[path] {
		t.Fatal("expected incremental statistics")
	}
	page, err := ReadTraceSummaries(dir, 3, 1, "")
	if err != nil || !page.HasMore || page.Items[0].Op != "after" {
		t.Fatal(page, err)
	}
	if err := os.WriteFile(path, []byte("{\"id\":5}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if info := TraceStorage(dir, 3); info.TotalTraces != 0 || info.TotalBytes != 0 {
		t.Fatal(info)
	}
	if _, err = ReadTraceByID(dir, 3, page.Items[0].ID); err == nil {
		t.Fatal("stale details")
	}
	ClearTraces(dir)
	if TraceStorage(dir, 3).TotalTraces != 0 {
		t.Fatal("stale statistics")
	}
}

func TestTraceOwnershipAndCalendar(t *testing.T) {
	dir := t.TempDir()
	AppendTrace(dir, Trace{Op: "fixture"})
	today := traceFilePath(dir, time.Now().Format("2006-01-02"))
	body, err := os.ReadFile(today)
	if err != nil {
		t.Fatal(err)
	}
	fixtures := map[string]string{"2026-99-99": string(body), "2025-02-29": string(body), "2001-01-02": "{\"id\":1,\"op\":\"other\"}\n" + string(body)}
	for date, content := range fixtures {
		if err := os.WriteFile(traceFilePath(dir, date), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(t.TempDir(), "logs")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	if ClearTraces(alias) == nil || PruneTraces(alias, 1) == nil {
		t.Fatal("symlink root accepted")
	}
	if _, err := os.Stat(today); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(dir, 0500); err != nil {
			t.Fatal(err)
		}
		err := ClearTraces(dir)
		if chmodErr := os.Chmod(dir, 0700); chmodErr != nil {
			t.Fatal(chmodErr)
		}
		if err == nil {
			t.Fatal("cleanup ignored permission error")
		}
	}
	if err := PruneTraces(dir, 1); err != nil {
		t.Fatal(err)
	}
	if err := ClearTraces(dir); err != nil {
		t.Fatal(err)
	}
	for date, want := range fixtures {
		if got, err := os.ReadFile(traceFilePath(dir, date)); err != nil || string(got) != want {
			t.Fatal("touched unrelated file", date, err)
		}
	}
}

func TestFullTraceQueueClearAndBoundedClose(t *testing.T) {
	var w TraceWriter
	dir := t.TempDir()
	release := make(chan struct{})
	entered := make(chan struct{})
	if err := w.enqueue(context.Background(), func() { close(entered); <-release }); err != nil {
		t.Fatal(err)
	}
	<-entered
	for i := 0; i < cap(w.jobs); i++ {
		if err := w.Append(context.Background(), dir, Trace{ID: int64(i)}, 3); err != nil {
			t.Fatal(err)
		}
	}
	clear := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := w.Clear(ctx, dir)
		clear <- err
	}()
	appendResult := make(chan error, 1)
	go func() { appendResult <- w.Append(context.Background(), dir, Trace{}, 3) }()
	deadline := time.Now().Add(time.Second)
	for w.Pending() <= int64(cap(w.jobs)) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- w.Close(ctx) }()
	select {
	case err := <-done:
		if err != context.DeadlineExceeded {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("Close deadlocked")
	}
	if err := <-appendResult; err != os.ErrClosed {
		t.Fatal("sender stuck", err)
	}
	if w.Pending() != int64(cap(w.jobs)) {
		t.Fatal(w.Pending())
	}
	close(release)
	drained, cancelDrain := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelDrain()
	if err := w.Close(drained); err != nil || w.Pending() != 0 {
		t.Fatal("did not drain", err)
	}
	select {
	case <-clear:
	case <-drained.Done():
		t.Fatal("clear deadlocked")
	}
	if err := w.Append(context.Background(), dir, Trace{}, 3); err != os.ErrClosed {
		t.Fatal(err)
	}
}
