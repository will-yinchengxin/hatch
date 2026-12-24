package executor

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"hatch/core/macos"
)

// TestMain points HOME at a temp dir so run-history archives written by the
// oneshot tests never land in the user's real Hatch data directory.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "hatch-executor-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// --- shellQuote ---

func TestShellQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"hello", "'hello'"},
		{"hello world", "'hello world'"},
		{"it's", "'it'\\''s'"},
		{"/usr/local/bin/tool", "'/usr/local/bin/tool'"},
	}
	for _, c := range cases {
		if got := shellQuote(c.in); got != c.want {
			t.Errorf("shellQuote(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestBuildZshArgs_GuardsMissingZshrc(t *testing.T) {
	args := buildZshArgs("/bin/echo", []string{"hello"})
	if len(args) != 3 {
		t.Fatalf("buildZshArgs returned %d args, want 3: %#v", len(args), args)
	}
	cmd := args[2]
	if !strings.Contains(cmd, `[[ -r "${ZDOTDIR:-$HOME}/.zshrc" ]]`) {
		t.Fatalf("zshrc source is not guarded: %q", cmd)
	}
	if !strings.Contains(cmd, `source "${ZDOTDIR:-$HOME}/.zshrc"`) {
		t.Fatalf("zshrc source command missing: %q", cmd)
	}
	if !strings.Contains(cmd, `exec '/bin/echo' 'hello'`) {
		t.Fatalf("script exec command missing: %q", cmd)
	}
}

func TestBuildScriptCommandForLog(t *testing.T) {
	got := buildScriptCommandForLog("/tmp/my tool.sh", []string{"hello hatch", "it's ok"})
	want := "'/tmp/my tool.sh' 'hello hatch' 'it'\\''s ok'"
	if got != want {
		t.Fatalf("command log = %q, want %q", got, want)
	}
}

// --- oneshot ---

func TestRunOneshot_Echo(t *testing.T) {
	res, err := RunOneshot("test-id", "/bin/echo", []string{"hello hatch"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Errorf("exit code: %d", res.ExitCode)
	}
	if !strings.Contains(res.Stdout, "hello hatch") {
		t.Errorf("stdout: %q", res.Stdout)
	}
}

func TestRunOneshot_ExitCode(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fail.sh")
	if err := os.WriteFile(script, []byte("#!/bin/bash\nexit 42\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := RunOneshot("fail", script, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 42 {
		t.Errorf("expected exit code 42, got %d", res.ExitCode)
	}
}

func TestRunOneshot_EmitsEvents(t *testing.T) {
	var logs []LogEvent
	var dones []DoneEvent

	// Use a fake emitter by wrapping the functions directly
	em := &testEmitter{
		onLog:  func(e LogEvent) { logs = append(logs, e) },
		onDone: func(e DoneEvent) { dones = append(dones, e) },
	}

	res, err := runOneshotWithTestEmitter("emit-id", "/bin/echo", []string{"line1"}, em)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Errorf("exit code: %d", res.ExitCode)
	}
	if len(logs) == 0 {
		t.Error("expected at least one log event")
	}
	if !strings.Contains(logs[0].Line, "[hatch] command: '/bin/echo' 'line1'") {
		t.Errorf("first log should include command, got %#v", logs[0])
	}
	if len(dones) != 1 {
		t.Errorf("expected 1 done event, got %d", len(dones))
	}
	if dones[0].ID != "emit-id" {
		t.Errorf("done event id: %q", dones[0].ID)
	}
}

func TestRunOneshot_Stderr(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "errout.sh")
	if err := os.WriteFile(script, []byte("#!/bin/bash\necho out\n>&2 echo err\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := RunOneshot("stderr-test", script, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Stdout, "out") {
		t.Errorf("stdout: %q", res.Stdout)
	}
	if !strings.Contains(res.Stderr, "err") {
		t.Errorf("stderr: %q", res.Stderr)
	}
}

// --- service manager ---

func TestServiceManager_StartStop(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "daemon.sh")
	pidFile := filepath.Join(dir, "daemon.pid")
	// Long-running background process
	if err := os.WriteFile(script, []byte("#!/bin/bash\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc := newManagedServiceManager(script, pidFile, nil)

	if err := svc.Start(nil); err != nil {
		t.Fatalf("start: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	status, pid := svc.Status()
	if status != StatusRunning {
		t.Errorf("expected running, got %s", status)
	}
	if pid == 0 {
		t.Error("expected non-zero pid")
	}

	if err := svc.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	status, _ = svc.Status()
	if status != StatusStopped {
		t.Errorf("expected stopped, got %s", status)
	}
}

func TestServiceManager_DoubleStart(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "daemon.sh")
	pidFile := filepath.Join(dir, "daemon.pid")
	if err := os.WriteFile(script, []byte("#!/bin/bash\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc := newManagedServiceManager(script, pidFile, nil)
	if err := svc.Start(nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	defer svc.Stop()

	if err := svc.Start(nil); err == nil {
		t.Error("expected error on double start")
	}
}

func TestServiceManager_StaleStatusReadOnly(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "stale.pid")
	// Write a PID that definitely doesn't exist
	if err := os.WriteFile(pidFile, []byte("999999999"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := newManagedServiceManager("/nonexistent", pidFile, nil)
	status, _ := svc.Status()
	if status != StatusStopped {
		t.Errorf("stale pid should report stopped, got %s", status)
	}
	if _, err := os.Stat(pidFile); err != nil {
		t.Error("status mutated a legacy file")
	}
}

func TestServiceManager_Restart(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "daemon.sh")
	pidFile := filepath.Join(dir, "daemon.pid")
	if err := os.WriteFile(script, []byte("#!/bin/bash\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc := newManagedServiceManager(script, pidFile, nil)
	if err := svc.Start(nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)

	_, pid1 := svc.Status()
	if err := svc.Restart(nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	defer svc.Stop()

	status, pid2 := svc.Status()
	if status != StatusRunning {
		t.Errorf("expected running after restart, got %s", status)
	}
	if pid1 == pid2 {
		t.Error("expected different pid after restart")
	}
}

// --- test helpers (avoid Wails context dependency in tests) ---

type testEmitter struct {
	onLog    func(LogEvent)
	onDone   func(DoneEvent)
	onStatus func(StatusEvent)
}

// runOneshotWithTestEmitter mirrors RunOneshot but uses testEmitter instead of *Emitter.
func runOneshotWithTestEmitter(id, scriptPath string, args []string, em *testEmitter) (*OneshotResult, error) {
	// Delegate to RunOneshot with nil Emitter, then re-emit via testEmitter.
	// To actually test emission we wire a thin shim.
	return runOneshotInternal(id, scriptPath, args, nil, func(line, stream string) {
		if em != nil && em.onLog != nil {
			em.onLog(LogEvent{ID: id, Line: line, Stream: stream})
		}
	}, func(code int) {
		if em != nil && em.onDone != nil {
			em.onDone(DoneEvent{ID: id, ExitCode: code})
		}
	})
}

// A start branch that backgrounds the real server and exits (the common
// `nohup … &` shape) stays visible, but its leader no longer proves identity.
func TestServiceManager_DaemonizingStartAndScriptStop(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "svc.sh")
	marker := filepath.Join(dir, "stopped")
	body := "#!/bin/zsh\ncase \"$1\" in\n  start) nohup sleep 30 >/dev/null 2>&1 &; echo started ;;\n  stop) touch " + marker + " ;;\nesac\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := newManagedServiceManager(script, filepath.Join(dir, "svc.pid"), nil)
	svc.Configure([]string{"start", "stop"}, "")
	if err := svc.Start(nil); err != nil {
		t.Fatal(err)
	}
	pid, err := svc.pidFromFile()
	if err != nil || pid <= 1 {
		t.Fatal("lost daemon group", err)
	}
	defer syscall.Kill(-pid, syscall.SIGKILL)
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) != syscall.ESRCH || macos.ProcessStartTime(pid) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("start branch did not exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st, group := svc.Status(); st != StatusRunning || group != pid {
		t.Fatalf("lost leaderless group %d: %s", pid, st)
	}
	if err := svc.Stop(); err == nil || !strings.Contains(err.Error(), "归属") {
		t.Fatalf("unverifiable leader: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Error("unverified stop branch ran")
	}
	time.Sleep(200 * time.Millisecond)
	if st, _ := svc.Status(); st != StatusRunning {
		t.Errorf("unverified group was killed: %s", st)
	}
}

func TestServiceManager_ScriptOwnedPidFile(t *testing.T) {
	if h, s := SplitPidFile("/tmp/hatch/x.pid"); h != "/tmp/hatch/x.pid" || s != "" {
		t.Errorf("hatch dir pid file: %q %q", h, s)
	}
	if h, s := SplitPidFile("/tmp/app-dev.pid"); h != "" || s != "/tmp/app-dev.pid" {
		t.Errorf("script pid file: %q %q", h, s)
	}
	dir := t.TempDir()
	own := filepath.Join(dir, "own.pid")
	if err := os.WriteFile(own, []byte(strconv.Itoa(os.Getpid())), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := newManagedServiceManager(filepath.Join(dir, "none.sh"), filepath.Join(dir, "hatch.pid"), nil)
	svc.Configure(nil, own)
	if st, _ := svc.Status(); st != StatusRunning {
		t.Errorf("live pid in the script's own pid file should count as running, got %s", st)
	}
}

func TestRunOneshotStreamsLongOutput(t *testing.T) {
	long := strings.Repeat("x", 150000)
	var output strings.Builder
	result, err := runOneshotInternal("long", "/bin/sh", []string{"-c", "printf '%s\\n%s\\n' \"$1\" after", "test", long}, nil, func(line, stream string) {
		if stream == "stdout" && !strings.HasPrefix(line, "[hatch]") {
			output.WriteString(line)
		}
	}, nil)
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("result=%v err=%v", result, err)
	}
	if got := output.String(); got != long+"after" {
		t.Fatalf("streamed %d bytes, want %d", len(got), len(long)+len("after"))
	}
	if len(result.Stdout) > 64<<10 || !strings.HasSuffix(result.Stdout, "after\n") {
		t.Fatal("captured stdout must have a bounded tail")
	}
}

func TestServicePIDGuardsAndConcurrentStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.pid")
	script := filepath.Join(dir, "svc.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	svc := newManagedServiceManager(script, path, nil)
	for _, raw := range []string{"-1", "0", "1", "4294967297", "abc", "999999999\n{\"Script\":\"another\"}"} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if svc.Stop() == nil || svc.Restart(nil) == nil {
			t.Fatal("accepted invalid PID or owner", raw)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()
	result := make(chan error, 2)
	for range 2 {
		go func() { result <- newManagedServiceManager(script, path, nil).Start(nil) }()
	}
	if a, b := <-result, <-result; (a == nil) == (b == nil) {
		t.Fatalf("expected one winner: %v %v", a, b)
	}
	for p, mode := range map[string]os.FileMode{dir: 0700, path: 0600} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != mode {
			t.Fatal(info, err)
		}
	}
	pid, err := svc.pidFromFile()
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(saved), strconv.Itoa(pid)+"\n") {
		t.Fatal("missing decimal PID")
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf("%d\n{\"Script\":%q,\"Started\":1}", pid, script)), 0600); err != nil {
		t.Fatal(err)
	}
	rejected := svc.Stop()
	if err := os.WriteFile(path, saved, 0600); err != nil {
		t.Fatal(err)
	}
	if rejected == nil || !macos.ProcessGroupAlive(pid) {
		t.Fatal("reused PID was signalled")
	}
	if err := svc.Stop(); err != nil {
		t.Fatal(err)
	}
	ext := filepath.Join(dir, "external.pid")
	if err := os.WriteFile(ext, []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	external := NewServiceManager(script, ext, nil)
	if external.pidFile == ext || external.scriptPidFile != ext {
		t.Fatal("external PID classified as managed")
	}
	svc.Configure(nil, ext)
	if err := svc.Stop(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(ext); string(b) != "1" {
		t.Fatal("modified external PID")
	}
}

func TestStopTimeoutRetainsPID(t *testing.T) {
	dir := t.TempDir()
	svc := newManagedServiceManager(filepath.Join(dir, "slow"), filepath.Join(dir, "slow.pid"), nil)
	svc.stopTimeout = 100 * time.Millisecond
	if err := os.WriteFile(svc.scriptPath, []byte("#!/bin/sh\ntrap '' TERM\necho ready\nexec /bin/sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := svc.Start(nil); err != nil {
		t.Fatal(err)
	}
	pid, err := svc.pidFromFile()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Kill(-pid, syscall.SIGKILL); svc.stopTimeout = time.Second; _ = svc.Stop() }()
	until := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(svc.logFile())
		if strings.Contains(string(b), "ready") {
			break
		}
		if time.Now().After(until) {
			t.Fatal("no startup marker")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := svc.Restart(nil); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("restart: %v", err)
	}
	if current, err := svc.pidFromFile(); err != nil || current != pid || !macos.ProcessGroupAlive(pid) {
		t.Fatal("lost PID after timeout")
	}
}

func TestStartupPIDWriteFailure(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "broken.pid")
	em := NewEmitter(func(_ string, p any) {
		if _, ok := p.(LogEvent); ok {
			if err := os.Mkdir(pidFile, 0700); err != nil {
				t.Error(err)
			}
		}
	})
	svc := newManagedServiceManager("/bin/sleep", pidFile, em)
	if err := svc.Start([]string{"30"}); err == nil || !strings.Contains(err.Error(), "write pidfile") {
		t.Fatalf("expected rollback: %v", err)
	}
}

func TestHistoryBeforeDoneAndConcurrentPrune(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := "/bin/echo"
	notified := false
	em := NewEmitter(func(_ string, p any) {
		if _, ok := p.(DoneEvent); !ok {
			return
		}
		notified = true
		runs, err := ListRuns(path)
		if err != nil || len(runs) != 1 {
			t.Fatalf("done before archive: %v %v", runs, err)
		}
		if b, err := GetRunLog(path, runs[0].ID); err != nil || !strings.Contains(b, "[out] archived") {
			t.Fatalf("missing output: %q %v", b, err)
		}
		for _, file := range []string{runs[0].LogPath, strings.TrimSuffix(runs[0].LogPath, ".log") + ".json", scriptHistoryDir(path), HistoryRoot()} {
			want := os.FileMode(0600)
			if filepath.Ext(file) == "" {
				want = 0700
			}
			if st, err := os.Stat(file); err != nil || st.Mode().Perm() != want {
				t.Fatalf("permissions: %s %v %v", file, st, err)
			}
		}
	})
	if _, err := RunOneshot("id", path, []string{"archived"}, em); err != nil || !notified {
		t.Fatal(err)
	}
	for i := range 100 {
		if err := os.WriteFile(filepath.Join(scriptHistoryDir(path), fmt.Sprintf("%d.json", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); PruneAllHistory(1) }()
	}
	wg.Wait()
	if entries, _ := os.ReadDir(scriptHistoryDir(path)); len(entries) > 2 {
		t.Fatal("pruning did not converge")
	}
}

func TestTailRingAndServiceFragments(t *testing.T) {
	data := strings.Repeat("中文😀", 40000)
	out, err := collectOutput(strings.NewReader(data), "stdout", nil)
	if err != nil || !utf8.ValidString(out) || len(out) > outputTailLimit || len(out) < outputTailLimit-3 || !strings.HasSuffix(data, out) {
		t.Fatalf("tail %d: %v", len(out), err)
	}
	var lines serviceLines
	var got strings.Builder
	emit := func(s, _ string) {
		if len(s) > outputTailLimit || !utf8.ValidString(s) {
			t.Fatal("invalid fragment")
		}
		got.WriteString(s)
	}
	for rest := data; len(rest) > 0; {
		n := min(len(rest), 137)
		lines.push([]byte(rest[:n]), emit)
		rest = rest[n:]
	}
	lines.push([]byte("\r\n"), emit)
	if got.String() != data {
		t.Fatal("stream lost data")
	}
	delay := 250 * time.Millisecond
	for i := 0; i < 10; i++ {
		delay = serviceDelay(delay, false)
	}
	if delay != 4*time.Second || serviceDelay(delay, true) != 250*time.Millisecond {
		t.Fatal("poll delay")
	}
}

func TestRecentIndexMutations(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if len(ListRecentRuns(5)) != 0 {
		t.Fatal("expected empty index")
	}
	for i := 0; i < 6; i++ {
		rec, err := newRunRecorder("/tmp/test.sh", []string{"arg"})
		if err != nil {
			t.Fatal(err)
		}
		rec.write("你好", "stdout")
		if err := rec.finalize(0); err != nil {
			t.Fatal(err)
		}
	}
	got := ListRecentRuns(2)
	if len(got) != 2 || got[0].StartedAt.Before(got[1].StartedAt) {
		t.Fatal(got)
	}
	got[0].Args[0] = "edited"
	if ListRecentRuns(1)[0].Args[0] != "arg" {
		t.Fatal("cached args leaked")
	}
	var wg sync.WaitGroup
	for _, row := range got {
		wg.Add(1)
		go func() { defer wg.Done(); _ = DeleteRun(row.Script, row.ID) }()
	}
	_ = ListRecentRuns(0)
	wg.Wait()
	if len(ListRecentRuns(0)) != 4 {
		t.Fatal("stale deletion")
	}
	PruneAllHistory(2)
	if len(ListRecentRuns(0)) != 2 {
		t.Fatal("stale prune")
	}
	row := ListRecentRuns(1)[0]
	if err := os.Remove(filepath.Join(scriptHistoryDir(row.Script), row.ID+".json")); err != nil {
		t.Fatal(err)
	}
	if len(ListRecentRuns(0)) != 1 {
		t.Fatal("external deletion")
	}
	CleanHistory()
	if len(ListRecentRuns(0)) != 0 {
		t.Fatal("stale cleanup")
	}
}

func BenchmarkTailRingWrite(b *testing.B) {
	var ring tailRing
	p := []byte("short output\n")
	ring.write(make([]byte, outputTailLimit))
	b.SetBytes(int64(len(p)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ring.write(p)
	}
	b.StopTimer()
	if !strings.HasSuffix(ring.String(), string(p)) {
		b.Fatal("missing tail")
	}
}

func BenchmarkListRecentRunsCached(b *testing.B) {
	b.Setenv("HOME", b.TempDir())
	dir := scriptHistoryDir("task")
	if err := os.MkdirAll(dir, 0700); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		id := strconv.Itoa(i)
		data, _ := json.Marshal(RunRecord{ID: id, StartedAt: time.Unix(int64(i), 0), StdoutTail: strings.Repeat("x", 512)})
		if err := os.WriteFile(filepath.Join(dir, id+".json"), data, 0600); err != nil {
			b.Fatal(err)
		}
	}
	if len(ListRecentRuns(0)) != 1000 {
		b.Fatal("cold load")
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(ListRecentRuns(20)) != 20 {
			b.Fatal("index")
		}
	}
}

func TestServiceRotationPreservesAppend(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(serviceLogLimit + 32); err != nil {
		t.Fatal(err)
	}
	child, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	if _, err = child.Seek(0, 2); err != nil {
		t.Fatal(err)
	}
	var emitted int
	sm := newManagedServiceManager("fixture", filepath.Join(dir, "test.pid"), NewEmitter(func(_ string, p any) {
		if l, ok := p.(LogEvent); ok {
			emitted += len(l.Line)
		}
	}))
	sm.follow(-1, f)
	if emitted != serviceLogLimit+32 {
		t.Fatal("dropped fragments", emitted)
	}
	if _, err = child.WriteString("after"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "after" {
		t.Fatal("rotation or sparse hole", len(data), err)
	}
}

func TestPIDOwnershipReadOnlyAndRecheck(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "same.sh")
	cmd := exec.Command("/bin/sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	pid := cmd.Process.Pid
	file := filepath.Join(dir, "same.pid")
	svc := newManagedServiceManager(script, file, nil)
	assertRefused := func(svc *ServiceManager) {
		t.Helper()
		if status, p := svc.Status(); status != StatusRunning || p != pid {
			t.Fatal(status, p)
		}
		if err := svc.Stop(); err == nil || !strings.Contains(err.Error(), "归属") {
			t.Fatal("expected explicit refusal", err)
		}
		if !macos.ProcessGroupAlive(pid) {
			t.Fatal("unrelated process terminated")
		}
	}
	for _, metadata := range []string{"", fmt.Sprintf("\n{\"Script\":%q}", script), fmt.Sprintf("\n{\"Started\":%d}", macos.ProcessStartTime(pid))} {
		if err := os.WriteFile(file, []byte(strconv.Itoa(pid)+metadata), 0600); err != nil {
			t.Fatal(err)
		}
		assertRefused(svc)
	}
	legacy := NewServiceManager(script, "", nil)
	legacy.pidFile = filepath.Join(dir, "missing.pid")
	legacy.legacyFile = file
	assertRefused(legacy)
	if err := svc.writePid(pid); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte(fmt.Sprintf("#!/bin/sh\necho %d > %q\n", pid, file)), 0700); err != nil {
		t.Fatal(err)
	}
	svc.Configure([]string{"stop"}, "")
	assertRefused(svc)
	if b, _ := os.ReadFile(file); strings.TrimSpace(string(b)) != strconv.Itoa(pid) {
		t.Fatal("stop did not replace owner metadata")
	}
}

func TestDefaultPIDDisambiguatesSameName(t *testing.T) {
	old := filepath.Join(hatchPidDir, "same.sh.pid")
	a := NewServiceManager("/a/same.sh", old, nil)
	b := NewServiceManager("/b/same.sh", "", nil)
	if a.pidFile == b.pidFile || a.pidFile == old || a.legacyFile != old || b.legacyFile != old || a.pidFile != defaultPidFile("/a/./same.sh") {
		t.Fatal(a.pidFile, b.pidFile)
	}
}

func TestHistoryRejectsEscapesAndPropagatesDelete(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := scriptHistoryDir("task")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root := historyRoot()
	for _, ext := range []string{".json", ".log"} {
		if err := os.WriteFile(filepath.Join(root, "victim"+ext), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reject := func(script, id string) {
		t.Helper()
		if _, err := GetRunLog(script, id); err == nil {
			t.Fatal("read", id)
		}
		if _, err := GetRunLogChunk(script, id, 0, 1); err == nil {
			t.Fatal("chunk", id)
		}
		if err := DeleteRun(script, id); err == nil {
			t.Fatal("delete", id)
		}
	}
	for _, id := range []string{"", ".", "..", "../victim", "a/b", "a\\b", "/victim"} {
		reject("task", id)
	}
	if err := os.Symlink(root, scriptHistoryDir("alias")); err != nil {
		t.Fatal(err)
	}
	reject("alias", "victim")
	if _, err := ListRuns("alias"); err == nil {
		t.Fatal("listed linked directory")
	}
	for _, ext := range []string{".json", ".log"} {
		if err := os.Symlink(filepath.Join(root, "victim"+ext), filepath.Join(dir, "link"+ext)); err != nil {
			t.Fatal(err)
		}
	}
	reject("task", "link")
	if _, err := ListRuns("task"); err == nil {
		t.Fatal("followed metadata link")
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.log"), []byte("stay"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "bad.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if DeleteRun("task", "bad") == nil {
		t.Fatal("ignored invalid sibling")
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.log")); err != nil {
		t.Fatal("partial delete")
	}
	for _, ext := range []string{".json", ".log"} {
		if b, err := os.ReadFile(filepath.Join(root, "victim"+ext)); err != nil || string(b) != "{}" {
			t.Fatal("escaped", ext, err)
		}
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(dir, 0500); err != nil {
			t.Fatal(err)
		}
		err := DeleteRun("task", "bad-permission")
		if err != nil {
			t.Fatal("missing file should be idempotent", err)
		}
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "protected.log"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0500); err != nil {
			t.Fatal(err)
		}
		err = DeleteRun("task", "protected")
		if chmodErr := os.Chmod(dir, 0700); chmodErr != nil {
			t.Fatal(chmodErr)
		}
		if err == nil {
			t.Fatal("permission error swallowed")
		}
	}
	if err := DeleteRun("task", "absent"); err != nil {
		t.Fatal(err)
	}
}
