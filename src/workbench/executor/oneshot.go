package executor

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"hatch/core/macos"
)

// OneshotResult is returned when the process exits.
type OneshotResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// NotifyHook is invoked after a oneshot completes (used for OS notifications).
type NotifyHook func(exitCode int, durationMs int64)

// RunOneshot executes scriptPath with args in a login zsh.
// Backwards-compatible wrapper around RunOneshotWithEnv.
func RunOneshot(id, scriptPath string, args []string, em *Emitter) (*OneshotResult, error) {
	return RunOneshotWithEnv(id, scriptPath, args, nil, em, nil)
}

// RunOneshotWithEnv adds env injection, run-history archiving, and a completion hook.
func RunOneshotWithEnv(id, scriptPath string, args []string, env map[string]string, em *Emitter, hook NotifyHook) (*OneshotResult, error) {
	return RunOneshotContext(context.Background(), id, scriptPath, args, env, em, hook)
}

// RunOneshotContext confines cancellation to the process group of this run.
func RunOneshotContext(ctx context.Context, id, scriptPath string, args []string, env map[string]string, em *Emitter, hook NotifyHook) (*OneshotResult, error) {
	var logFn func(line, stream string)
	var doneFn func(code int)

	rec, archiveErr := newRunRecorder(scriptPath, args)

	if em != nil {
		em.Status(id, "running")
	}
	logFn = func(line, stream string) {
		if em != nil {
			em.Log(id, line, stream)
		}
		rec.write(line, stream)
	}
	doneFn = func(code int) {
		var durMs int64
		if rec != nil {
			archiveErr = rec.finalize(code)
			durMs = rec.record.DurationMs
		}
		if archiveErr != nil {
			slog.Warn("run history archive failed", "script", scriptPath, "error", archiveErr)
		}
		if em != nil {
			em.Done(id, code)
			if code == 0 {
				em.Status(id, "stopped")
			} else {
				em.Status(id, "error")
			}
		}

		if hook != nil {
			hook(code, durMs)
		}
	}

	return runCommand(ctx, scriptPath, args, env, logFn, doneFn)
}

func runOneshotInternal(
	_ string,
	scriptPath string,
	args []string,
	env map[string]string,
	logFn func(line, stream string),
	doneFn func(code int),
) (*OneshotResult, error) {
	return runCommand(context.Background(), scriptPath, args, env, logFn, doneFn)
}

func runCommand(ctx context.Context, scriptPath string, args []string, env map[string]string, logFn func(string, string), doneFn func(int)) (*OneshotResult, error) {
	cmdArgs := buildZshArgs(scriptPath, args)
	cmd := exec.CommandContext(ctx, "/bin/zsh", cmdArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if len(env) > 0 {
		cmd.Env = mergeEnv(env)
	}
	if logFn != nil {
		logFn("[hatch] command: "+buildScriptCommandForLog(scriptPath, args), "stdout")
		if len(env) > 0 {
			// Names only: values may be tokens and the log is archived to run history.
			keys := make([]string, 0, len(env))
			for k := range env {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			logFn("[hatch] env: "+strings.Join(keys, ", "), "stdout")
		}
	}

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		doneFnOnError(doneFn)
		return nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		doneFnOnError(doneFn)
		return nil, fmt.Errorf("stderr pipe: %w", err)
	}

	cmd.Cancel = func() error {
		pgid := cmd.Process.Pid
		if pgid <= 1 {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-pgid, syscall.SIGTERM)
		deadline := time.Now().Add(350 * time.Millisecond)
		for macos.ProcessGroupAlive(pgid) && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if macos.ProcessGroupAlive(pgid) {
			err = syscall.Kill(-pgid, syscall.SIGKILL)
		}
		// A detached descendant may still hold a pipe open.
		stdoutPipe.Close()
		stderrPipe.Close()
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	if err := cmd.Start(); err != nil {
		doneFnOnError(doneFn)
		return nil, fmt.Errorf("start: %w", err)
	}

	var stdout, stderr string
	var stdoutErr, stderrErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		stdout, stdoutErr = collectOutput(stdoutPipe, "stdout", logFn)
	}()
	go func() {
		defer wg.Done()
		stderr, stderrErr = collectOutput(stderrPipe, "stderr", logFn)
	}()
	wg.Wait()

	exitCode := 0
	if err := cmd.Wait(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			doneFnOnError(doneFn)
			return nil, err
		}
	}

	if readErr := errors.Join(stdoutErr, stderrErr); readErr != nil {
		doneFnOnError(doneFn)
		return nil, readErr
	}

	if doneFn != nil {
		doneFn(exitCode)
	}

	return &OneshotResult{
		ExitCode: exitCode,
		Stdout:   stdout,
		Stderr:   stderr,
	}, nil
}

func doneFnOnError(doneFn func(int)) {
	if doneFn != nil {
		doneFn(-1)
	}
}

const outputTailLimit = 64 << 10

type tailRing struct {
	buf       [outputTailLimit]byte
	pos, size int
}

func (r *tailRing) write(p []byte) {
	if len(p) >= len(r.buf) {
		p = p[len(p)-len(r.buf):]
	}
	n := copy(r.buf[r.pos:], p)
	copy(r.buf[:], p[n:])
	r.pos = (r.pos + len(p)) % len(r.buf)
	r.size = min(len(r.buf), r.size+len(p))
}

func (r *tailRing) String() string {
	if r.size < len(r.buf) {
		return string(r.buf[:r.size])
	}
	out := make([]byte, r.size)
	n := copy(out, r.buf[r.pos:])
	copy(out[n:], r.buf[:r.pos])
	for len(out) > 0 && !utf8.RuneStart(out[0]) {
		out = out[1:]
	}
	return string(out)
}

// collectOutput emits ordinary lines as before and breaks very long lines into
// bounded chunks. Only the last outputTailLimit bytes are retained in the result.
func collectOutput(src io.Reader, stream string, logFn func(line, stream string)) (string, error) {
	r := bufio.NewReaderSize(src, outputTailLimit)
	var tail tailRing
	var pending []byte
	fragmented := false
	for {
		part, err := r.ReadSlice('\n')
		tail.write(part)
		chunk := part
		if len(pending) > 0 {
			chunk = append(pending, part...)
			pending = nil
		}
		endOfLine := bytes.HasSuffix(chunk, []byte{'\n'})
		if endOfLine {
			chunk = bytes.TrimSuffix(chunk[:len(chunk)-1], []byte{'\r'})
		}
		if err == bufio.ErrBufferFull {
			// Keep a split UTF-8 sequence (or a potential CRLF) for the next chunk.
			split := len(chunk)
			for i := split - 1; i >= 0 && i >= split-utf8.UTFMax; i-- {
				if utf8.RuneStart(chunk[i]) {
					if !utf8.FullRune(chunk[i:]) || chunk[i] == '\r' {
						pending = bytes.Clone(chunk[i:])
						chunk = chunk[:i]
					}
					break
				}
			}
		}
		if logFn != nil && (len(chunk) > 0 || (endOfLine && !fragmented)) {
			logFn(string(chunk), stream)
		}
		if err == bufio.ErrBufferFull {
			fragmented = true
			continue
		}
		if err == io.EOF {
			return tail.String(), nil
		}
		if err != nil {
			return tail.String(), fmt.Errorf("%s: %w", stream, err)
		}
		fragmented = false
	}
}

// mergeEnv combines os.Environ() with override map (override wins).
func mergeEnv(override map[string]string) []string {
	out := os.Environ()
	for k, v := range override {
		out = append(out, k+"="+v)
	}
	return out
}

// buildZshArgs constructs the argv for a login zsh that sources ~/.zshrc.
func buildZshArgs(scriptPath string, args []string) []string {
	cmd := `if [[ -r "${ZDOTDIR:-$HOME}/.zshrc" ]]; then source "${ZDOTDIR:-$HOME}/.zshrc"; fi; exec ` + shellQuote(scriptPath)
	for _, a := range args {
		cmd += " " + shellQuote(a)
	}
	return []string{"-l", "-c", cmd}
}

func buildScriptCommandForLog(scriptPath string, args []string) string {
	cmd := shellQuote(scriptPath)
	for _, a := range args {
		cmd += " " + shellQuote(a)
	}
	return cmd
}

func shellQuote(s string) string {
	result := "'"
	for _, c := range s {
		if c == '\'' {
			result += "'\\''"
		} else {
			result += string(c)
		}
	}
	return result + "'"
}
