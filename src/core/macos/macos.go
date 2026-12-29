// Package macos wraps the macOS command-line integrations Hatch relies on:
// login-shell CLI lookup, Finder open, notifications, sounds and speech.
package macos

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"hatch/core/fsutil"

	"golang.org/x/sys/unix"
)

type cliKey struct {
	name, home, path, zdot string
	version                bool
}
type cliResult struct {
	value string
	until time.Time
	info  os.FileInfo
	ready chan struct{}
}

var cliCache = struct {
	sync.Mutex
	entries map[cliKey]*cliResult
}{entries: map[cliKey]*cliResult{}}

// InvalidateCLICache also detaches in-flight probes. They will only
// publish to their original entries, never repopulate the new generation.
func InvalidateCLICache() {
	cliCache.Lock()
	clear(cliCache.entries)
	cliCache.Unlock()
}

func cachedCLI(name string, version bool) string {
	key := cliKey{name, os.Getenv("HOME"), os.Getenv("PATH"), os.Getenv("ZDOTDIR"), version}
	for {
		cliCache.Lock()
		old := cliCache.entries[key]
		if old != nil {
			if old.ready != nil {
				done := old.ready
				cliCache.Unlock()
				<-done
				continue
			}
			if time.Now().Before(old.until) {
				cliCache.Unlock()
				if old.value == "" {
					return ""
				}
				path := old.value
				if version {
					path = name
				}
				if fi, err := os.Stat(path); err == nil && old.info != nil && os.SameFile(fi, old.info) && fi.Size() == old.info.Size() && fi.Mode() == old.info.Mode() && fi.ModTime().Equal(old.info.ModTime()) {
					return old.value
				}
				cliCache.Lock()
				if cliCache.entries[key] == old {
					delete(cliCache.entries, key)
				}
				cliCache.Unlock()
				continue
			}
		}
		entry := &cliResult{ready: make(chan struct{})}
		if len(cliCache.entries) >= 512 {
			for k, v := range cliCache.entries {
				if v.ready == nil {
					delete(cliCache.entries, k)
					break
				}
			}
		}
		cliCache.entries[key] = entry
		cliCache.Unlock()
		var value string
		var probeErr error
		if version {
			value, probeErr = cliVersion(name)
		} else {
			value = findCLI(name)
		}
		ttl := 10 * time.Second
		var info os.FileInfo
		if value != "" {
			if probeErr == nil {
				ttl = time.Minute
			}
			path := value
			if version {
				path = name
			}
			info, _ = os.Stat(path)
		}
		cliCache.Lock()
		entry.value, entry.until, entry.info = value, time.Now().Add(ttl), info
		close(entry.ready)
		entry.ready = nil
		cliCache.Unlock()
		return value
	}
}

// FindCLI locates a user-installed command. Finder/Dock launches do not inherit
// the interactive shell PATH, so check the native installer destination and
// then a login zsh that also sources ~/.zshrc for user-managed PATH entries.
func FindCLI(name string) string { return cachedCLI(name, false) }

func findCLI(name string) string {
	if path, err := exec.LookPath(name); err == nil && path != "" {
		return path
	}
	if home, err := os.UserHomeDir(); err == nil {
		if path, err := exec.LookPath(filepath.Join(home, ".local", "bin", name)); err == nil {
			return path
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/zsh", "-l", "-c", `source ~/.zshrc >/dev/null 2>&1; whence -p "$0"`, name)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	path := strings.TrimSpace(lines[len(lines)-1])
	if !filepath.IsAbs(path) {
		return ""
	}
	path, err = exec.LookPath(path)
	if err != nil {
		return ""
	}
	return path
}

// CLIVersion runs `<path> --version` and returns the trimmed output.
func CLIVersion(path string) string { return cachedCLI(path, true) }

func cliVersion(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// LoginShellPATH returns $PATH as seen by a login zsh.
func LoginShellPATH() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/zsh", "-l", "-c", "echo $PATH")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// SourceZshrcAsync runs `source ~/.zshrc` in a background login shell.
func SourceZshrcAsync() {
	go func() {
		_ = exec.Command("/bin/zsh", "-l", "-c", "source ~/.zshrc 2>/dev/null || true").Run()
	}()
}

// Open opens a file, directory or URL with the default macOS handler.
func Open(target string) error {
	return startAsync(exec.Command("open", target))
}

// Reveal selects target in a Finder window.
func Reveal(target string) error {
	return startAsync(exec.Command("open", "-R", target))
}

// MoveToTrash moves path into ~/.Trash (renaming on collision) so the user can
// still restore it from Finder. Returns the new location.
func MoveToTrash(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	trash := filepath.Join(home, ".Trash")
	if err := os.MkdirAll(trash, 0o700); err != nil {
		return "", err
	}
	base := filepath.Base(path)
	dst := filepath.Join(trash, base)
	if _, err := os.Stat(dst); err == nil {
		ext := filepath.Ext(base)
		dst = filepath.Join(trash, fmt.Sprintf("%s %s%s", strings.TrimSuffix(base, ext), time.Now().Format("150405"), ext))
	}
	if err := os.Rename(path, dst); err != nil {
		// A file on another volume can't be renamed into ~/.Trash; let Finder
		// move it to that volume's own trash instead.
		if errors.Is(err, syscall.EXDEV) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			return "", trashWithFinder(ctx, path)
		}
		return "", err
	}
	return dst, nil
}

func trashWithFinder(ctx context.Context, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	script := fmt.Sprintf("tell application \"Finder\" to delete (POSIX file %q as alias)", abs)
	cmd := exec.CommandContext(ctx, "osascript", "-e", script)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return fmt.Errorf("移到废纸篓失败: %w", ctx.Err())
	}
	if err != nil {
		return fmt.Errorf("移到废纸篓失败: %w %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Notify triggers a macOS notification banner via osascript. Best-effort:
// errors are swallowed (the user may have notifications disabled).
func Notify(title, body string) {
	go func() { _ = NotifyChecked(title, body) }()
}

// NotifyChecked reports a failure to submit the notification to macOS.
func NotifyChecked(title, body string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	script := fmt.Sprintf(`display notification "%s" with title "%s"`, esc.Replace(body), esc.Replace(title))
	return exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script).Run()
}

// Beep plays the system alert sound.
func Beep() {
	_ = startAsync(exec.Command("osascript", "-e", "beep"))
}

// Say speaks text with the macOS `say` command without blocking the caller.
func Say(text string) error {
	sayPath := "/usr/bin/say"
	if _, err := os.Stat(sayPath); err != nil {
		var lookErr error
		sayPath, lookErr = exec.LookPath("say")
		if lookErr != nil {
			return fmt.Errorf("macOS say command not found")
		}
	}
	return startAsync(exec.Command(sayPath, text))
}

func startAsync(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

// UtunInterfaces lists "utunN: <ipv4>" for every utun interface with an IPv4
// address, which is how Hatch detects that some VPN tunnel is up.
func UtunInterfaces() (bool, []string) {
	ifOut, _ := exec.Command("ifconfig").Output()
	var currentIface string
	var interfaces []string
	for _, line := range strings.Split(string(ifOut), "\n") {
		if strings.HasPrefix(line, "utun") {
			currentIface = strings.SplitN(line, ":", 2)[0]
		} else if currentIface != "" && strings.Contains(line, "inet ") && !strings.Contains(line, "inet6") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				interfaces = append(interfaces, currentIface+": "+fields[1])
			}
			currentIface = ""
		} else if !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, " ") {
			currentIface = ""
		}
	}
	return len(interfaces) > 0, interfaces
}

// ProcessStartTime returns zero when the leader cannot be identified.
func ProcessStartTime(pid int) int64 {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp == nil || int(kp.Proc.P_pid) != pid {
		return 0
	}
	return kp.Proc.P_starttime.Nano()
}

// ReadPIDFile bounds both legacy PID files and Hatch owner metadata.
func ReadPIDFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular PID file")
	}
	return fsutil.ReadLimited(f, 16384)
}

// ParsePID bounds the value before conversion to Darwin's signed pid_t.
func ParsePID(raw string) (int, error) {
	first, _, _ := strings.Cut(raw, "\n")
	n, err := strconv.ParseUint(strings.TrimSpace(first), 10, 31)
	if err != nil || n <= 1 {
		return 0, fmt.Errorf("invalid or reserved PID")
	}
	return int(n), nil
}

func ProcessGroupAlive(pgid int) bool {
	if pgid <= 1 || pgid > 1<<31-1 {
		return false
	}
	err := syscall.Kill(-pgid, 0)
	return err == nil || err == syscall.EPERM
}

func PIDAlive(raw string) bool {
	pid, err := ParsePID(raw)
	if err != nil {
		return false
	}
	err = syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
