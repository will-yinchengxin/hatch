package executor

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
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

	svc := NewServiceManager(script, pidFile, nil)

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

	svc := NewServiceManager(script, pidFile, nil)
	if err := svc.Start(nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	defer svc.Stop()

	if err := svc.Start(nil); err == nil {
		t.Error("expected error on double start")
	}
}

func TestServiceManager_StaleStopCleansUp(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "stale.pid")
	// Write a PID that definitely doesn't exist
	if err := os.WriteFile(pidFile, []byte("999999999"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := NewServiceManager("/nonexistent", pidFile, nil)
	status, _ := svc.Status()
	if status != StatusStopped {
		t.Errorf("stale pid should report stopped, got %s", status)
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Error("stale pidfile should have been removed")
	}
}

func TestServiceManager_Restart(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "daemon.sh")
	pidFile := filepath.Join(dir, "daemon.pid")
	if err := os.WriteFile(script, []byte("#!/bin/bash\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc := NewServiceManager(script, pidFile, nil)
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
// `nohup … &` shape) must stay "running", and stop must reach the script.
func TestServiceManager_DaemonizingStartAndScriptStop(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "svc.sh")
	marker := filepath.Join(dir, "stopped")
	body := "#!/bin/zsh\ncase \"$1\" in\n  start) nohup sleep 30 >/dev/null 2>&1 &; echo started ;;\n  stop) touch " + marker + " ;;\nesac\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := NewServiceManager(script, filepath.Join(dir, "svc.pid"), nil)
	svc.Configure([]string{"start", "stop"}, "")
	if err := svc.Start(nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond) // the start branch itself has exited by now
	if st, _ := svc.Status(); st != StatusRunning {
		t.Fatalf("backgrounded child should keep the service running, got %s", st)
	}
	if err := svc.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("stop should run the script's stop branch")
	}
	time.Sleep(200 * time.Millisecond)
	if st, _ := svc.Status(); st != StatusStopped {
		t.Errorf("expected stopped after Stop, got %s", st)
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
	svc := NewServiceManager(filepath.Join(dir, "none.sh"), filepath.Join(dir, "hatch.pid"), nil)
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
