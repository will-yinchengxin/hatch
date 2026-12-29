package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"hatch/core/datadir"
	"hatch/core/fsutil"
	"hatch/core/macos"
)

// ServiceStatus represents the runtime state of a service script.
type ServiceStatus string

const (
	StatusRunning ServiceStatus = "running"
	StatusStopped ServiceStatus = "stopped"
	StatusUnknown ServiceStatus = "unknown"
)

// hatchPidDir holds Hatch-owned pid files and service logs.
const hatchPidDir = datadir.PIDDir

// serviceActionTimeout bounds `<script> stop|status|reload` runs.
const serviceActionTimeout = 15 * time.Second

// ServiceManager controls start/stop/restart for a single service script.
//
// A service is started as `<script> start [args]` in its own process group and
// the group id is kept in pidFile. The service counts as running while any
// process of that group is alive, so start branches that background the real
// server (`nohup … &`) and exit stay tracked. Output goes to a log file next to
// the pid file — not a pipe, so the service survives Hatch quitting — and is
// tailed into the console while the group lives.
type ServiceManager struct {
	scriptPath string
	pidFile    string // Hatch-owned: process-group id of the last start
	legacyFile string
	em         *Emitter

	op            *sync.Mutex
	stopTimeout   time.Duration
	mu            sync.Mutex
	commands      []string // case arms detected in the script (start/stop/…)
	scriptPidFile string   // optional pid file the script maintains itself
}

func NewServiceManager(scriptPath, pidFile string, em *Emitter) *ServiceManager {
	managed, external := SplitPidFile(pidFile)
	s := newManagedServiceManager(scriptPath, managed, em)
	s.scriptPidFile = external
	return s
}

func newManagedServiceManager(scriptPath, pidFile string, em *Emitter) *ServiceManager {
	legacy := filepath.Join(hatchPidDir, filepath.Base(scriptPath)+".pid")
	if pidFile == "" || filepath.Clean(pidFile) == legacy || pidFile == defaultPidFile(scriptPath) {
		pidFile = defaultPidFile(scriptPath)
	} else {
		legacy = ""
	}
	return &ServiceManager{
		scriptPath: scriptPath, legacyFile: legacy,
		pidFile:     filepath.Clean(pidFile),
		op:          datadir.PIDLock(pidFile),
		stopTimeout: 5 * time.Second,
		em:          em,
	}
}

// SplitPidFile separates a configured pid file into the Hatch-owned group file
// (empty = default) and a pid file the script writes itself: anything outside
// /tmp/hatch belongs to the script, and Hatch must not overwrite or delete it.
func SplitPidFile(pidFile string) (hatchFile, scriptFile string) {
	if pidFile == "" || strings.HasPrefix(filepath.Clean(pidFile), hatchPidDir+"/") {
		return pidFile, ""
	}
	return "", pidFile
}

// Configure records the script's detected commands and its own pid file.
// Action words are passed to the script only when it handles them.
func (s *ServiceManager) Configure(commands []string, scriptPidFile string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append([]string(nil), commands...)
	s.scriptPidFile = scriptPidFile
}

func (s *ServiceManager) handles(cmd string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.commands {
		if c == cmd {
			return true
		}
	}
	return false
}

// Start launches the service in the background.
// Returns an error if the service is already running.
func (s *ServiceManager) Start(args []string) error {
	return s.StartWithEnv(args, nil)
}

// StartWithEnv launches the service with optional env overrides.
func (s *ServiceManager) StartWithEnv(args []string, env map[string]string) error {
	s.op.Lock()
	defer s.op.Unlock()
	return s.start(args, env)
}

func (s *ServiceManager) start(args []string, env map[string]string) error {
	if _, err := s.pidFromFile(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if st, pid := s.statusLocked(); st == StatusRunning {
		return fmt.Errorf("service already running (pid %d)", pid)
	}
	if s.handles("start") {
		args = append([]string{"start"}, args...)
	}

	cmd := newBackgroundCmd("/bin/zsh", buildZshArgs(s.scriptPath, args)...)
	if len(env) > 0 {
		cmd.Env = mergeEnv(env)
	}
	logPath := s.logFile()
	if err := s.ensurePIDDir(); err != nil {
		return err
	}
	// Separate inodes keep a previous follower from truncating a restarted service.
	tmp, err := os.CreateTemp(filepath.Dir(logPath), ".service-*")
	if err != nil {
		return err
	}
	logf, err := os.OpenFile(tmp.Name(), os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0600)
	if err == nil {
		err = os.Rename(tmp.Name(), logPath)
	}
	if err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		if logf != nil {
			logf.Close()
		}
		return fmt.Errorf("open service log: %w", err)
	}
	cmd.Stdout, cmd.Stderr = logf, logf
	s.log("[hatch] command: "+buildScriptCommandForLog(s.scriptPath, args), "stdout")

	err = cmd.Start()
	logf.Close() // the child keeps its own descriptor
	if err != nil {
		tmp.Close()
		s.status("error")
		return fmt.Errorf("start: %w", err)
	}
	pgid := cmd.Process.Pid // Setpgid: the leader's pid is the group id
	if err := s.writePid(pgid); err != nil {
		if pgid > 1 {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		tmp.Close()
		return fmt.Errorf("write pidfile: %w", err)
	}
	s.status("running")

	go func() { _ = cmd.Wait() }()
	go s.follow(pgid, tmp)
	return nil
}

const serviceLogLimit = 10 << 20

type serviceLines struct {
	pending    []byte
	fragmented bool
}

func (l *serviceLines) push(p []byte, emit func(string, string)) {
	for len(p) > 0 {
		n := min(len(p), outputTailLimit-len(l.pending))
		if end := bytes.IndexByte(p[:n], '\n'); end >= 0 {
			l.pending = append(l.pending, p[:end]...)
			line := bytes.TrimSuffix(l.pending, []byte("\r"))
			if len(line) > 0 || !l.fragmented {
				emit(string(line), "stdout")
			}
			l.pending = l.pending[:0]
			l.fragmented = false
			p = p[end+1:]
			continue
		}
		l.pending = append(l.pending, p[:n]...)
		p = p[n:]
		if len(l.pending) == outputTailLimit {
			split := len(l.pending)
			for i := split - 1; i >= split-utf8.UTFMax; i-- {
				if utf8.RuneStart(l.pending[i]) {
					if !utf8.FullRune(l.pending[i:]) || l.pending[i] == '\r' {
						split = i
					}
					break
				}
			}
			emit(string(l.pending[:split]), "stdout")
			l.pending = l.pending[:copy(l.pending, l.pending[split:])]
			l.fragmented = true
		}
	}
}

func serviceDelay(delay time.Duration, active bool) time.Duration {
	if active {
		return 250 * time.Millisecond
	}
	return min(4*time.Second, delay*2)
}

// The child uses O_APPEND. Truncate only the private inode opened at start,
// never reopen an untrusted path or leave a sparse hole after truncation.
func (s *ServiceManager) follow(pgid int, f *os.File) {
	defer f.Close()
	var lines serviceLines
	var buf [32 << 10]byte
	var offset, rotateAt int64
	delay := 250 * time.Millisecond
	for {
		alive := macos.ProcessGroupAlive(pgid)
		active := false
		for {
			n, err := f.ReadAt(buf[:], offset)
			if n > 0 {
				active = true
				lines.push(buf[:n], s.log)
				offset += int64(n)
			}
			if offset >= serviceLogLimit && rotateAt == 0 {
				// Drain the observed backlog before truncating, even if the writer
				// crossed the threshold while the follower was asleep.
				if fi, statErr := f.Stat(); statErr == nil {
					rotateAt = fi.Size()
				}
			}
			if rotateAt > 0 && offset >= rotateAt && f.Truncate(0) == nil {
				offset, rotateAt = 0, 0
			}
			if err != nil || n == 0 {
				break
			}
		}
		if !alive {
			if len(lines.pending) > 0 {
				s.log(string(lines.pending), "stdout")
			}
			s.op.Lock()
			defer s.op.Unlock()
			if current, err := s.readPID(s.pidFile); (err == nil && current.pid == pgid && current.Script == s.scriptPath && current.Started > 0) || os.IsNotExist(err) {
				if err == nil {
					s.removePid()
				}
				s.status("stopped")
			}
			return
		}
		delay = serviceDelay(delay, active)
		time.Sleep(delay)
	}
}

// Stop runs the script's own `stop` branch when it has one, then sends SIGTERM
// to whatever is left of the service's process group.
func (s *ServiceManager) Stop() error {
	s.op.Lock()
	defer s.op.Unlock()
	return s.stop()
}

func (s *ServiceManager) stop() error {
	record, err := s.readPID(s.pidFile)
	pid := record.pid
	if errors.Is(err, os.ErrNotExist) && s.legacyFile != "" {
		if old, e := s.readPID(s.legacyFile); e == nil && macos.ProcessGroupAlive(old.pid) {
			return fmt.Errorf("无法验证进程归属，旧 PID 文件仅供查询")
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if pid > 1 {
		if err := s.verifySignal(record); err != nil {
			return err
		}
	}
	var actionErr error
	if s.handles("stop") {
		actionErr = s.RunAction("stop", nil)
		if actionErr != nil {
			s.log("[hatch] stop command: "+actionErr.Error(), "stderr")
		}
	}
	if pid > 1 {
		if macos.ProcessGroupAlive(pid) {
			if err := s.verifySignal(record); err != nil {
				return err
			}
			if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
				return fmt.Errorf("signal: %w", err)
			}
			deadline := time.Now().Add(s.stopTimeout)
			for macos.ProcessGroupAlive(pid) {
				if !time.Now().Before(deadline) {
					return fmt.Errorf("timeout waiting for process group %d to exit; PID retained", pid)
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
		if current, err := s.readPID(s.pidFile); errors.Is(err, os.ErrNotExist) {
			// The script already removed the record.
		} else if err != nil {
			return err
		} else if current != record {
			return fmt.Errorf("PID owner changed during stop")
		} else if err := s.removePid(); err != nil {
			return err
		}
	}
	if st, pid := s.statusLocked(); st == StatusRunning {
		return fmt.Errorf("script-owned PID %d still running", pid)
	}
	s.status("stopped")
	return actionErr
}

// Write always consumes the entire chunk, even after filling the preview.
type actionOutput struct {
	data    []byte
	omitted bool
}

func (out *actionOutput) Write(p []byte) (int, error) {
	n := min(len(p), outputTailLimit-len(out.data))
	out.data = append(out.data, p[:n]...)
	out.omitted = out.omitted || n < len(p)
	return len(p), nil
}

// RunAction runs `<script> <action>` (stop, status, reload, …) to completion
// and streams its output to the console.
func (s *ServiceManager) RunAction(action string, env map[string]string) error {
	defer s.em.Flush()
	ctx, cancel := context.WithTimeout(context.Background(), serviceActionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/zsh", buildZshArgs(s.scriptPath, []string{action})...)
	if len(env) > 0 {
		cmd.Env = mergeEnv(env)
	}
	s.log("[hatch] command: "+buildScriptCommandForLog(s.scriptPath, []string{action}), "stdout")
	cmd.WaitDelay = time.Second
	var out actionOutput
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	for _, line := range strings.Split(strings.TrimRight(strings.ToValidUTF8(string(out.data), "�"), "\n"), "\n") {
		if line != "" {
			s.log(line, "stdout")
		}
	}
	if out.omitted {
		s.log("[hatch] 输出超过 64 KiB，后续内容已省略", "stderr")
	}
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s 超时（%s）", action, serviceActionTimeout)
	}
	return err
}

// Restart stops then starts the service.
func (s *ServiceManager) Restart(args []string) error {
	return s.RestartWithEnv(args, nil)
}

// RestartWithEnv stops then starts the service with env overrides.
func (s *ServiceManager) RestartWithEnv(args []string, env map[string]string) error {
	s.op.Lock()
	defer s.op.Unlock()
	if err := s.stop(); err != nil {
		return err
	}
	return s.start(args, env)
}

// Status reports running while the started process group has a live member,
// or while the pid in the script's own pid file is alive (which also covers a
// service started outside Hatch).
func (s *ServiceManager) Status() (ServiceStatus, int) {
	s.op.Lock()
	defer s.op.Unlock()
	return s.statusLocked()
}

func (s *ServiceManager) statusLocked() (ServiceStatus, int) {
	if pid, err := s.pidFromFile(); err == nil {
		if macos.ProcessGroupAlive(pid) {
			return StatusRunning, pid
		}
	} else if errors.Is(err, os.ErrNotExist) && s.legacyFile != "" {
		if old, e := s.readPID(s.legacyFile); e == nil && macos.ProcessGroupAlive(old.pid) {
			return StatusRunning, old.pid
		}
	}
	s.mu.Lock()
	scriptPidFile := s.scriptPidFile
	s.mu.Unlock()
	if scriptPidFile != "" {
		if data, err := macos.ReadPIDFile(scriptPidFile); err == nil {
			if pid, err := macos.ParsePID(string(data)); err == nil {
				if err := syscall.Kill(pid, 0); err == nil || err == syscall.EPERM {
					return StatusRunning, pid
				}
			}
		}
	}
	return StatusStopped, 0
}

func (s *ServiceManager) log(line, stream string) {
	if s.em != nil {
		s.em.Log(s.scriptPath, line, stream)
	}
}

func (s *ServiceManager) status(st string) {
	if s.em != nil {
		s.em.Status(s.scriptPath, st)
	}
}

// --- PID file helpers ---

func (s *ServiceManager) logFile() string {
	return strings.TrimSuffix(s.pidFile, ".pid") + ".log"
}

func (s *ServiceManager) ensurePIDDir() error {
	dir := filepath.Dir(s.pidFile)
	return datadir.EnsurePIDDir(dir)
}

type pidOwner struct {
	Script  string
	Started int64
}

func (s *ServiceManager) writePid(pid int) error {
	if pid <= 1 || pid > 1<<31-1 {
		return fmt.Errorf("invalid PGID")
	}
	if err := s.ensurePIDDir(); err != nil {
		return err
	}
	meta, err := json.Marshal(pidOwner{Script: s.scriptPath, Started: macos.ProcessStartTime(pid)})
	if err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(s.pidFile, []byte(fmt.Sprintf("%d\n%s\n", pid, meta)), 0600)
}

type pidRecord struct {
	pid int
	pidOwner
}

func (s *ServiceManager) readPID(path string) (r pidRecord, err error) {
	if err = datadir.CheckPIDDir(filepath.Dir(path)); err != nil {
		return
	}
	info, err := os.Lstat(path)
	if err != nil {
		return
	}
	if !info.Mode().IsRegular() || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return r, fmt.Errorf("unsafe PID file")
	}
	data, err := macos.ReadPIDFile(path)
	if err != nil {
		return
	}
	if r.pid, err = macos.ParsePID(string(data)); err != nil {
		return
	}
	_, meta, _ := strings.Cut(string(data), "\n")
	if strings.TrimSpace(meta) != "" && (json.Unmarshal([]byte(meta), &r.pidOwner) != nil || r.Script != "" && r.Script != s.scriptPath) {
		return r, fmt.Errorf("无法验证进程归属: PID owner mismatch for %s", s.scriptPath)
	}
	return
}

func (s *ServiceManager) pidFromFile() (int, error) {
	r, err := s.readPID(s.pidFile)
	return r.pid, err
}

// Unverifiable groups are status-only. Recheck immediately before signaling,
// even if the stop branch returned success and left the PGID unchanged.
func (s *ServiceManager) verifySignal(before pidRecord) error {
	r, err := s.readPID(s.pidFile)
	if err != nil {
		return fmt.Errorf("无法验证进程归属: %w", err)
	}
	group, err := syscall.Getpgid(r.pid)
	if err != nil || group != r.pid || before != r || r.Script == "" || r.Script != s.scriptPath || r.Started <= 0 || macos.ProcessStartTime(r.pid) != r.Started || r.pid == syscall.Getpgrp() {
		return fmt.Errorf("无法验证进程归属，拒绝终止进程组 %d", before.pid)
	}
	return nil
}

func (s *ServiceManager) removePid() error {
	err := os.Remove(s.pidFile)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func defaultPidFile(scriptPath string) string {
	return datadir.ServicePIDPath(scriptPath)
}
