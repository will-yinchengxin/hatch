//go:build darwin

package hostmonitor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type wakeTicker struct {
	tick    chan time.Time
	stopped chan struct{}
}

type fakeWake struct {
	t                                                         *testing.T
	m                                                         CaffeinateManager
	mu                                                        sync.Mutex
	now                                                       time.Time
	user, battery, lid, raw                                   string
	helper, disabled, cancel, badRule, badAssertions, badRead bool
	root, shell, policy                                       string
	useFixture, failOff, failRootCheck, failXattr             bool
	commands, prompts, holds                                  []string
	ruleFile, rule                                            string
	current                                                   map[int]bool
	next                                                      int
	tickers                                                   []wakeTicker
	notifications                                             chan string
}

func newFakeWake(t *testing.T) *fakeWake {
	t.Helper()
	f := &fakeWake{
		root: t.TempDir(), t: t, now: time.Unix(1700000000, 0), user: "dev.test-1", helper: true,
		lid:     `    | "AppleClamshellState" = No`,
		battery: "Now drawing from 'AC Power'\n -InternalBattery-0 (id=23) 88%; charging; present: true",
		current: make(map[int]bool), notifications: make(chan string, 4),
	}
	f.m.env = wakeEnv{
		command:     f.command,
		now:         func() time.Time { return f.now },
		currentUser: func() (string, error) { return f.user, nil },
		acquireAssertions: func(seconds int, display bool) (func(), error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.badAssertions {
				return nil, errors.New("IOKit failed")
			}
			f.next++
			id := f.next
			f.holds = append(f.holds, fmt.Sprintf("acquire %d %t", seconds, display))
			f.current[id] = display
			return func() {
				f.mu.Lock()
				defer f.mu.Unlock()
				if _, ok := f.current[id]; !ok {
					t.Error("double release", id)
				}
				delete(f.current, id)
				f.holds = append(f.holds, fmt.Sprintf("release %d", id))
			}, nil
		},
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			if d != 30*time.Second {
				t.Error(d)
			}
			tk := wakeTicker{make(chan time.Time), make(chan struct{})}
			f.tickers = append(f.tickers, tk)
			return tk.tick, func() { close(tk.stopped) }
		},
		notify: func(title, body string) { f.notifications <- title + body },
	}
	t.Cleanup(func() {
		f.m.Shutdown()
		for _, tk := range f.tickers {
			waitWake(t, tk.stopped)
		}
		if len(f.current) != 0 {
			t.Error("unreleased assertions", f.current)
		}
	})
	return f
}

func waitWake[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("missing wake event")
	}
	var zero T
	return zero
}

func (f *fakeWake) command(ctx context.Context, path string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if deadline, ok := ctx.Deadline(); !ok || (path != "/usr/bin/osascript" && time.Until(deadline) > 3*time.Second) {
		f.t.Error("invalid timeout", path)
	}
	cmd := path + " " + strings.Join(args, " ")
	f.commands = append(f.commands, cmd)
	fail := errors.New("command failed")
	switch cmd {
	case "/usr/bin/pmset -g":
		if f.badRead {
			return " SleepDisabled 1\n", fail
		}
		if f.disabled {
			return "System-wide power settings:\n SleepDisabled\t1\n", nil
		}
		return " SleepDisabled 0\n", nil
	case "/usr/bin/pmset -g assertions":
		if f.badRead {
			return "garbage", fail
		}
		return f.raw, nil
	case "/usr/bin/pmset -g batt":
		if f.badRead {
			return f.battery, fail
		}
		return f.battery, nil
	case "/usr/sbin/ioreg -r -k AppleClamshellState -d 1":
		if f.badRead {
			return f.lid, fail
		}
		return f.lid, nil
	case "/usr/bin/sudo -n -l":
		if f.policy != "" {
			return f.policy, nil
		}
		if f.useFixture {
			data, err := os.ReadFile(f.root + "/rules/hatch_disablesleep")
			if err != nil || !strings.Contains(string(data), "NOPASSWD:") {
				return "", fail
			}
			return completePolicy, nil
		}
		if !f.helper {
			return "", fail
		}
		return completePolicy, nil
	case "/usr/bin/sudo -n /usr/bin/pmset -a disablesleep 0", "/usr/bin/sudo -n /usr/bin/pmset -a disablesleep 1":
		if !f.helper {
			return "", fail
		}
		f.disabled = args[4] == "1"
		return "", nil
	}
	if path == "/usr/sbin/visudo" && len(args) == 2 && args[0] == "-cf" {
		f.ruleFile = args[1]
		for name, mode := range map[string]os.FileMode{f.ruleFile: 0600, filepath.Dir(f.ruleFile): 0700} {
			info, err := os.Stat(name)
			if err != nil || info.Mode().Perm() != mode {
				f.t.Error(name, info, err)
			}
		}
		data, err := os.ReadFile(f.ruleFile)
		if err != nil {
			f.t.Error(err)
		}
		f.rule = string(data)
		if f.badRule {
			return "syntax error", fail
		}
		return "parsed OK", nil
	}
	if path == "/usr/bin/osascript" && len(args) == 2 && args[0] == "-e" {
		script := args[1]
		f.prompts = append(f.prompts, script)
		if f.cancel {
			return "User canceled. (-128)", fail
		}
		switch script {
		case `do shell script "/usr/bin/pmset -a disablesleep 1" with administrator privileges`:
			f.disabled = true
		case `do shell script "/usr/bin/pmset -a disablesleep 0" with administrator privileges`:
			f.disabled = false
		default:
			return f.transaction(ctx, script)
		}
		return "", nil
	}
	f.t.Errorf("unexpected command %q", cmd)
	return "", fail
}

const completePolicy = "    (root) NOPASSWD: /usr/bin/pmset -a disablesleep 0, /usr/bin/pmset -a disablesleep 1"

// Exercise the generated transaction in a private fixture. Never invoke a
// privileged program or read the real sudoers directory, even on failure.
func (f *fakeWake) transaction(ctx context.Context, script string) (string, error) {
	q, ok := strings.CutPrefix(script, "do shell script ")
	q, tail := strings.CutSuffix(q, " with administrator privileges")
	sh, err := strconv.Unquote(q)
	if !ok || !tail || err != nil || !strings.HasPrefix(sh, "set -eu\n") || !strings.Contains(sh, helperPath) {
		return "", errors.New("unexpected admin script")
	}
	f.shell = sh
	f.useFixture = true
	// The actual caller must be able to list policy while the transaction waits.
	pm := "fake_pmset() { if [ \"$1\" = -g ]; then echo ' SleepDisabled 0'; else echo off > " + wakeQuote(f.root+"/off") + "; fi; }\n"
	if f.failOff {
		pm = "fake_pmset() { return 1; }\n"
	}
	xattr := "/usr/bin/true"
	if f.failXattr {
		xattr = "/usr/bin/false"
	}
	valid := "/usr/bin/true"
	if f.failRootCheck {
		valid = "/usr/bin/false"
	}
	sh = strings.NewReplacer(
		sudoersDir, wakeQuote(f.root+"/rules"),
		"/usr/bin/install -d -m 0750 -o root -g wheel", "/bin/mkdir -m 0750",
		"/usr/sbin/chown root:wheel", "/usr/bin/true",
		"/usr/bin/xattr -c", xattr,
		"/usr/sbin/visudo", valid,
		"/usr/bin/pmset", "fake_pmset",
		"/bin/sleep 0.1", "/bin/sleep 0.01",
	).Replace(sh)
	// Keep the pmset paths inside the rule literal unchanged.
	sh = strings.ReplaceAll(sh, "fake_pmset -a disablesleep 0, fake_pmset -a disablesleep 1", wakeOff+", "+wakeOn)
	for _, bad := range []string{"/private/etc/", "/usr/bin/sudo", "/usr/bin/osascript", "/usr/sbin/visudo", "/usr/sbin/chown", "/usr/bin/install"} {
		if strings.Contains(sh, bad) {
			return "", fmt.Errorf("unsafe fixture %s", bad)
		}
	}
	f.mu.Unlock()
	out, err := exec.CommandContext(ctx, "/bin/sh", "-c", pm+sh).CombinedOutput()
	f.mu.Lock()
	if _, statErr := os.Stat(f.root + "/off"); statErr == nil {
		f.disabled = false
	}
	return string(out), err
}

func TestWakeHelperProbes(t *testing.T) {
	for _, tc := range []struct {
		name, policy string
		want         bool
	}{
		{"password", "(root) " + wakeOff + ", " + wakeOn, false},
		{"unrelated", "(ALL) NOPASSWD: /usr/bin/true\n(root) PASSWD: " + wakeOff + ", " + wakeOn, false},
		{"only-off", "(root) NOPASSWD: " + wakeOff, false},
		{"only-on", "(root) NOPASSWD: " + wakeOn, false},
		{"prefix", completePolicy + "0", false},
		{"wildcard", completePolicy + "*", false},
		{"wrong-run-as", "(daemon) NOPASSWD: " + wakeOff + ", " + wakeOn, false},
		{"reset", "(root) NOPASSWD: " + wakeOff + ", PASSWD: " + wakeOn, false},
		{"separate", "(root) NOPASSWD: " + wakeOn + "\n(root) NOPASSWD: " + wakeOff, true},
		{"combined", completePolicy, true},
		{"passwd-all-after", completePolicy + "\n(root) PASSWD: ALL", false},
		{"default-all-after", completePolicy + "\n(root) ALL", false},
		{"default-off-after", completePolicy + "\n(root) " + wakeOff, false},
		{"default-on-after", completePolicy + "\n(root) " + wakeOn, false},
		{"negated-off", completePolicy + "\n!" + wakeOff, false},
		{"negated-on-in-list", completePolicy + ", !" + wakeOn, false},
		{"passwd-all-in-list", completePolicy + ", PASSWD: ALL", false},
		{"bare-pmset", completePolicy + "\n(ALL : ALL) /usr/bin/pmset", false},
		{"directory", completePolicy + "\n(root) /usr/bin/", false},
		{"glob-path", completePolicy + "\n(root) /usr/*/pm*", false},
		{"glob-args", completePolicy + "\n(root) /usr/bin/pmset -a disablesleep ?", false},
		{"unknown-tag", completePolicy + "\n(root) UNKNOWN: " + wakeOff, false},
		{"unrecognized-run-as", completePolicy + "\n(root,daemon) " + wakeOn, false},
		{"alias", completePolicy + "\n(root) PMSET_COMMANDS", false},
		{"default-before", "(root) ALL\n" + completePolicy, true},
		{"regrant-one", completePolicy + "\n(root) " + wakeOff + "\n(root) NOPASSWD: " + wakeOff, true},
		{"one-line-regrant", completePolicy + ", PASSWD: ALL, NOPASSWD: " + wakeOff + ", " + wakeOn, true},
		{"unrelated-after", completePolicy + "\n(root) /usr/bin/true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWake(t)
			f.policy = tc.policy
			f.helper = !tc.want
			if s := f.m.Status(); s.HelperInstalled != tc.want {
				t.Fatal(s)
			}
			if !slices.Contains(f.commands, "/usr/bin/sudo -n -l") || len(f.commands) != 4 {
				t.Fatal(f.commands)
			}
			if err := f.m.env.setSystemSleepDisabled(true, false); (err == nil) != f.helper {
				t.Fatal(err)
			}
		})
	}
}

func TestWakeHelperLifecycle(t *testing.T) {
	f := newFakeWake(t)
	f.helper = false
	s, err := f.m.InstallLidSleepHelper()
	if err != nil || !s.HelperInstalled || len(f.prompts) != 1 {
		t.Fatal(s, err)
	}
	const rule = "# Managed by Hatch — passwordless lid-closed sleep toggle\ndev.test-1 ALL=(root) NOPASSWD: /usr/bin/pmset -a disablesleep 0, /usr/bin/pmset -a disablesleep 1\n"
	if f.rule != rule || f.commands[0] != "/usr/sbin/visudo -cf "+f.ruleFile || !strings.HasPrefix(f.commands[1], "/usr/bin/osascript -e ") {
		t.Fatal(f.rule, f.commands)
	}
	if _, err := os.Stat(filepath.Dir(f.ruleFile)); !os.IsNotExist(err) {
		t.Fatal("temporary directory retained", err)
	}
	script := f.shell
	if strings.Contains(script, f.ruleFile) || strings.Contains(script, "install -m") || strings.Contains(script, "/bin/cp") {
		t.Fatal(script)
	}
	if data, err := os.ReadFile(f.root + "/rules/hatch_disablesleep"); err != nil || string(data) != rule {
		t.Fatal(string(data), err)
	}
	if info, err := os.Stat(f.root + "/rules/hatch_disablesleep"); err != nil || info.Mode().Perm() != 0440 {
		t.Fatal(info, err)
	}
	for _, part := range []string{
		"if [ ! -d /private/etc/sudoers.d ]; then /usr/bin/install -d -m 0750 -o root -g wheel",
		"/usr/bin/head -n 1", "/usr/bin/mktemp -d /private/etc/sudoers.d/.hatch.",
		`/bin/chmod 0700 "$stage"`, "umask 0377", `/usr/bin/printf '%s\n'`,
		`/bin/chmod -N "$stage/rule"`, `/usr/bin/xattr -c "$stage/rule"`, `/usr/sbin/chown root:wheel "$stage/rule"`,
		`/bin/chmod 0440 "$stage/rule"`, `[ -f "$stage/rule" ]`, `[ ! -L "$stage/rule" ]`, "/usr/bin/stat -f %l",
		`/usr/sbin/visudo -cf "$stage/rule"`, `/bin/ln "$target" "$stage/old"`, `/bin/mv -f "$stage/rule" "$target"`,
	} {
		_, tail, ok := strings.Cut(script, part)
		if !ok {
			t.Fatal(part, script)
		}
		script = tail
	}
	if wakeQuote("a'b") != `'a'\''b'` {
		t.Fatal("unsafe quoting")
	}
	f.helper = true // Enable execution independently of the listing.
	before, err := f.m.StartWake(WakeStartOptions{PreventLidSleep: true, LowBatteryGuard: true}, nil)
	if err != nil || !f.disabled {
		t.Fatal(before, err)
	}
	after, err := f.m.UninstallLidSleepHelper()
	if err != nil || !after.Active || after.StartedAt != before.StartedAt || after.HelperInstalled || after.PreventLidSleep ||
		after.SystemSleepDisabled == nil || *after.SystemSleepDisabled || len(f.prompts) != 2 {
		t.Fatal(after, err)
	}
	waitWake(t, f.tickers[0].stopped)
}

func TestWakeHelperRejectsUnsafeInput(t *testing.T) {
	for _, name := range []string{"", "a b", "abc;id", "user\nroot", "ALL", "ADMINS", "abc'", "a*"} {
		f := newFakeWake(t)
		f.user = name
		if _, err := f.m.InstallLidSleepHelper(); err == nil || f.ruleFile != "" || len(f.prompts) != 0 {
			t.Fatal(name, err)
		}
	}
	f := newFakeWake(t)
	f.badRule = true
	if _, err := f.m.InstallLidSleepHelper(); err == nil || !strings.Contains(err.Error(), "syntax error") || len(f.prompts) != 0 {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(f.ruleFile)); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	f.badRule = false
	f.policy = "(root) NOPASSWD: " + wakeOff
	if s, err := f.m.InstallLidSleepHelper(); err == nil || s.HelperInstalled {
		t.Fatal(s, err)
	}
}

func TestWakeRestoreAndDiagnose(t *testing.T) {
	f := newFakeWake(t)
	f.disabled = true
	f.lid = `"AppleClamshellState" = Yes`
	f.raw = fmt.Sprintf("Listed by owning process:\n pid %d(Hatch): PreventUserIdleSystemSleep named: \"Hatch Keep Awake\"\n pid 0(other): PreventUserIdleDisplaySleep named: \"Hatch Keep Awake\"\n", os.Getpid())
	s, err := f.m.Start(60, false, nil)
	if err != nil || !s.ResidualSleepDisabled || len(s.Warnings) == 0 || s.LidClosed == nil || !*s.LidClosed ||
		s.OnACPower == nil || !*s.OnACPower || s.BatteryPercent == nil || *s.BatteryPercent != 88 {
		t.Fatal(s, err)
	}
	f.now = f.now.Add(61 * time.Second)
	d := f.m.Diagnose()
	if d.RawAssertions != f.raw || d.CheckedAt != f.now.UnixMilli() || d.Status.CheckedAt != d.CheckedAt || !d.Status.Active ||
		len(d.Checks) != 5 || !f.disabled || len(f.holds) != 1 {
		t.Fatal(d)
	}
	for i, id := range []string{"session", "lid_sleep", "helper", "power", "assertions"} {
		c := d.Checks[i]
		if c.ID != id || c.Label == "" || c.Detail == "" || c.Level != []string{"warn", "warn", "ok", "ok", "ok"}[i] {
			t.Fatal(c)
		}
	}
	if !strings.Contains(d.Checks[4].Detail, "1 条 Hatch") || strings.Contains(d.Checks[4].Detail, "other") {
		t.Fatal(d)
	}
	if s = f.m.Status(); s.Active || !s.ResidualSleepDisabled {
		t.Fatal(s)
	}
	f.helper = false
	s, err = f.m.RestoreSystemSleep()
	if err != nil || s.ResidualSleepDisabled || f.disabled || s.LastEndReason != "restored" || len(f.prompts) != 1 {
		t.Fatal(s, err)
	}
	f.badRead = true
	d = f.m.Diagnose()
	if d.RawAssertions != "" || d.Checks[4].Level != "warn" || d.Checks[1].Level != "warn" || d.Status.SystemSleepDisabled != nil ||
		d.Status.LidClosed != nil || d.Status.OnACPower != nil || d.Status.BatteryPercent != nil {
		t.Fatal(d)
	}
}

func TestWakeAuthorization(t *testing.T) {
	for _, helper := range []bool{false, true} {
		f := newFakeWake(t)
		f.helper = helper
		s, err := f.m.StartWake(WakeStartOptions{PreventLidSleep: true}, nil)
		if err != nil || !s.Active || !s.PreventLidSleep || s.SystemSleepDisabled == nil || !*s.SystemSleepDisabled || s.ResidualSleepDisabled {
			t.Fatal(s, err)
		}
		if f.commands[0] != "/usr/bin/sudo -n /usr/bin/pmset -a disablesleep 1" {
			t.Fatal(f.commands)
		}
		s, err = f.m.Stop()
		if err != nil || s.Active || f.disabled || s.LastEndReason != "manual" {
			t.Fatal(s, err)
		}
		if (helper && len(f.prompts) != 0) || (!helper && len(f.prompts) != 2) {
			t.Fatal(f.prompts)
		}
	}
}

func TestWakeMissingPowerData(t *testing.T) {
	f := newFakeWake(t)
	for _, raw := range []string{"", "Now drawing from 'Battery Power'\n -InternalBattery-0 -1%; discharging;",
		"Now drawing from 'Battery Power'\n -InternalBattery-0 101%; discharging;",
		"Now drawing from 'Battery Power'\n -InternalBattery-0 0%; present: false"} {
		f.battery = raw
		if s := f.m.Status(); s.BatteryPercent != nil {
			t.Fatal(s)
		}
	}
	f.lid = "no lid"
	if f.m.Status().LidClosed != nil {
		t.Fatal("fabricated lid state")
	}
}

func TestWakeHelperTransactionRollback(t *testing.T) {
	for _, tc := range []struct {
		name, previous string
		invalid        bool
	}{
		{"new", "", false},
		{"update", "# Managed by Hatch — old\nold rule\n", false},
		{"foreign", "# local policy\n# Managed by Hatch\n", false},
		{"root-validation", "# Managed by Hatch\nold rule\n", true},
		{"xattr-failure", "# Managed by Hatch\nold rule\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeWake(t)
			dir := f.root + "/rules"
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := dir + "/hatch_disablesleep"
			if tc.previous != "" {
				if err := os.WriteFile(path, []byte(tc.previous), 0440); err != nil {
					t.Fatal(err)
				}
			}
			f.policy = "(root) NOPASSWD: " + wakeOff
			f.failRootCheck = tc.invalid
			f.failXattr = tc.name == "xattr-failure"
			s, err := f.m.InstallLidSleepHelper()
			if err == nil || s.HelperInstalled || len(f.prompts) != 1 {
				t.Fatal(s, err)
			}
			if (tc.invalid || f.failXattr) && strings.Contains(err.Error(), "回滚") {
				t.Fatal("published before validation", err)
			}
			if tc.name == "foreign" && !strings.Contains(err.Error(), "非 Hatch") {
				t.Fatal(err)
			}
			if (tc.name == "new" || tc.name == "update") && !strings.Contains(err.Error(), "回滚") {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if tc.previous == "" && !os.IsNotExist(err) || string(data) != tc.previous {
				t.Fatal(string(data), err)
			}
			if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
				t.Fatal(info, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) > 1 {
				t.Fatal(entries, err)
			}
		})
	}
}

func TestWakeHelperUninstallFailure(t *testing.T) {
	for _, failOff := range []bool{true, false} {
		f := newFakeWake(t)
		if err := os.Mkdir(f.root+"/rules", 0700); err != nil {
			t.Fatal(err)
		}
		file := f.root + "/rules/hatch_disablesleep"
		const original = "# foreign rule\n"
		if err := os.WriteFile(file, []byte(original), 0440); err != nil {
			t.Fatal(err)
		}
		if _, err := f.m.StartWake(WakeStartOptions{PreventLidSleep: true, LowBatteryGuard: true}, nil); err != nil {
			t.Fatal(err)
		}
		f.failOff = failOff
		s, err := f.m.UninstallLidSleepHelper()
		if err == nil || !s.Active || s.PreventLidSleep != failOff || f.disabled != failOff || len(f.current) != 1 {
			t.Fatal(s, err)
		}
		if !failOff {
			waitWake(t, f.tickers[0].stopped)
		}
		if data, err := os.ReadFile(file); err != nil || string(data) != original {
			t.Fatal(string(data), err)
		}
		off, check, remove := strings.Index(f.shell, wakeOff), strings.Index(f.shell, "/usr/bin/head"), strings.Index(f.shell, "/bin/rm -f")
		if off < 0 || check <= off || remove <= check {
			t.Fatal(f.shell)
		}
	}
}

func TestCachedHelperKeepsLivePowerChecks(t *testing.T) {
	f := newFakeWake(t)
	_ = f.m.Status()
	_ = f.m.Status()
	probes, power := 0, 0
	for _, cmd := range f.commands {
		switch cmd {
		case "/usr/bin/sudo -n -l":
			probes++
		case "/usr/bin/pmset -g":
			power++
		}
	}
	if probes != 1 || power != 2 {
		t.Fatalf("helper=%d power=%d", probes, power)
	}
	f.m.env.helper.invalidate()
	f.helper = false
	if f.m.Status().HelperInstalled {
		t.Fatal("stale helper")
	}
}
