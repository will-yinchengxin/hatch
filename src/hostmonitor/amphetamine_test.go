//go:build darwin

package hostmonitor

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	testAmphetamineApp    = "/Applications/Amphetamine.app"
	testAmphetamineHome   = "/Users/test-amphetamine"
	testAmphetaminePrefs  = testAmphetamineHome + "/Library/Containers/com.if.Amphetamine/Data/Library/Preferences/com.if.Amphetamine.plist"
	testAmphetamineAssert = "  pid 42(Amphetamine): [0x1] PreventUserIdleSystemSleep named: \"session\""
	testAmphetamineRaw    = "Assertion status system-wide:\n   PreventUserIdleSystemSleep 1\n" +
		"Listed by owning process:\n" + testAmphetamineAssert + "\n" +
		"  pid 51(caffeinate): [0x2] PreventUserIdleDisplaySleep named: \"idle\"\n"
	testAmphetamineScriptHead = `if application id "com.if.Amphetamine" is not running then return "not-running"
tell application id "com.if.Amphetamine"
`
	testAmphetamineSessionGuard = "if not (session is active) then return \"__NO_SESSION__\"\n"
	testAmphetamineScriptTail   = `set activeFlag to (session is active)
set secondsLeft to (session time remaining)
set triggerFlag to (session is Trigger)
set closedFlag to (closed display mode enabled)
set displayFlag to (display sleep allowed)
return (activeFlag as text) & "|" & (secondsLeft as text) & "|" & (triggerFlag as text) & "|" & (closedFlag as text) & "|" & (displayFlag as text)
end tell`
)

type amphetamineFileInfo struct {
	fs.FileInfo
	dir bool
}

func (info amphetamineFileInfo) IsDir() bool { return info.dir }

type amphetamineFake struct {
	t             *testing.T
	env           amphetamineEnv
	files         map[string]amphetamineFileInfo
	fileErrors    map[string]error
	stats         []string
	prefs         map[string]string
	plistErr      error
	mas           bool
	now           time.Time
	elapsed       time.Duration
	calls         [][]string
	openCalls     int
	openErr       error
	probeCount    int
	psOut         string
	psErr         error
	readyOnProbe  int
	spotlight     string
	scriptOut     string
	scriptErr     error
	pmsetSleep    string
	sleepErr      error
	assertions    string
	assertionsErr error
}

func newAmphetamineFake(t *testing.T) *amphetamineFake {
	t.Helper()
	f := &amphetamineFake{
		t: t, files: map[string]amphetamineFileInfo{testAmphetamineApp: {dir: true}},
		fileErrors: make(map[string]error), prefs: make(map[string]string),
		mas: true, readyOnProbe: 1, scriptOut: "true|0|false|true|false\n",
		now:        time.Unix(1_700_000_000, 123_000_000),
		pmsetSleep: "System-wide power settings:\n SleepDisabled 1\nCurrent in use:\n sleep 10\n",
		assertions: testAmphetamineRaw,
	}
	f.env = amphetamineEnv{
		home: testAmphetamineHome,
		run:  f.run,
		stat: func(path string) (fs.FileInfo, error) {
			f.stats = append(f.stats, path)
			if err, ok := f.fileErrors[path]; ok {
				return nil, err
			}
			if file, ok := f.files[path]; ok {
				return file, nil
			}
			return nil, fs.ErrNotExist
		},
		findCLI: func(name string) bool {
			if name != "mas" {
				t.Fatalf("unexpected CLI lookup %q", name)
			}
			return f.mas
		},
		now: func() time.Time { return f.now.Add(f.elapsed) },
		sleep: func(delay time.Duration) {
			if delay != 250*time.Millisecond {
				t.Fatalf("poll interval = %v, want 250ms", delay)
			}
			f.elapsed += delay
		},
	}
	return f
}

func testAmphetamineProcessProbe() []string {
	return []string{"/bin/ps", "-xww", "-U", strconv.Itoa(os.Getuid()), "-o", "uid=,comm="}
}

func (f *amphetamineFake) run(ctx context.Context, path string, args ...string) (string, error) {
	f.t.Helper()
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 5*time.Second {
		f.t.Fatalf("command lacks a bounded context: %q %q", path, args)
	}
	f.calls = append(f.calls, append([]string{path}, args...))
	switch path {
	case "/usr/libexec/PlistBuddy":
		if len(args) != 3 || args[0] != "-c" {
			f.t.Fatalf("unexpected PlistBuddy argv: %q", args)
		}
		if args[1] == "Print :CFBundleShortVersionString" {
			return " 5.3.2\n", nil
		}
		if args[2] != testAmphetaminePrefs {
			f.t.Fatalf("unexpected preferences read: %q", args)
		}
		if f.plistErr != nil {
			return "", f.plistErr
		}
		switch args[1] {
		case "Print :Allow Closed-Display Sleep", "Print :Allow Display Sleep":
			return `Print: Entry, ":Allow", Does Not Exist`, errors.New("exit status 1")
		case `Print ":Allow Closed-Display Sleep"`, `Print ":Allow Display Sleep"`:
		default:
			f.t.Fatalf("unexpected PlistBuddy command: %q", args)
		}
		key := strings.TrimSuffix(strings.TrimPrefix(args[1], `Print ":`), `"`)
		if value, ok := f.prefs[key]; ok {
			return value, nil
		}
		return "", fs.ErrNotExist
	case "/usr/bin/mdfind":
		f.expectArgs(args, "kMDItemCFBundleIdentifier == 'com.if.Amphetamine'")
		return f.spotlight, nil
	case "/bin/ps":
		f.expectArgs(args, testAmphetamineProcessProbe()[1:]...)
		f.probeCount++
		if f.readyOnProbe > 0 && f.probeCount >= f.readyOnProbe {
			return strconv.Itoa(os.Getuid()) + " " + testAmphetamineApp + "/Contents/MacOS/Amphetamine\n", nil
		}
		return f.psOut, f.psErr
	case "/usr/bin/osascript":
		if len(args) != 2 || args[0] != "-e" {
			f.t.Fatalf("unexpected osascript args: %q", args)
		}
		return f.scriptOut, f.scriptErr
	case "/usr/bin/pmset":
		if slices.Equal(args, []string{"-g"}) {
			return f.pmsetSleep, f.sleepErr
		}
		f.expectArgs(args, "-g", "assertions")
		return f.assertions, f.assertionsErr
	case "/usr/bin/open":
		f.openCalls++
		return "", f.openErr
	default:
		f.t.Fatalf("unexpected command: %q %q", path, args)
		return "", nil
	}
}

func (f *amphetamineFake) expectArgs(got []string, want ...string) {
	f.t.Helper()
	if !slices.Equal(got, want) {
		f.t.Fatalf("args = %q, want %q", got, want)
	}
}

func (f *amphetamineFake) expectScript(commands ...string) {
	f.t.Helper()
	var scripts, want []string
	for _, call := range f.calls {
		if call[0] == "/usr/bin/osascript" {
			scripts = append(scripts, call[2])
		}
	}
	for _, body := range commands {
		want = append(want, testAmphetamineScriptHead+body+testAmphetamineScriptTail)
	}
	if !slices.Equal(scripts, want) {
		f.t.Fatalf("AppleScript calls = %q, want %q", scripts, want)
	}
}

func (f *amphetamineFake) noScriptOrOpen() {
	f.t.Helper()
	for _, call := range f.calls {
		if call[0] == "/usr/bin/osascript" || call[0] == "/usr/bin/open" {
			f.t.Fatalf("unexpected app interaction: %q", call)
		}
	}
}

func assertAmphetamineBool(t *testing.T, got *bool, want bool) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("optional bool = %v, want %t", got, want)
	}
}

func assertAmphetamineError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestAmphetamineInspectRunning(t *testing.T) {
	for _, tt := range []struct {
		name, output                        string
		remaining                           int
		active, trigger, closed, display    bool
		sleepDisabled, mas, protect, warned bool
	}{
		{"indefinite", "true|0|false|true|false", 0, true, false, true, false, true, true, true, false},
		{"timed", "true|285|false|false|true", 285, true, false, false, true, false, false, false, false},
		{"trigger", "true|-1|true|true|true", -1, true, true, true, true, true, true, true, true},
		{"trigger_time_only", "true|-1|false|false|false", -1, true, false, false, false, false, true, false, true},
		{"trigger_flag_only", "true|120|true|false|false", 120, true, true, false, false, false, true, false, true},
		{"app_or_date", "true|-2|false|true|true", -2, true, false, true, true, false, true, false, false},
		{"idle", "false|-3|false|false|true", -3, false, false, false, true, false, true, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.scriptOut, f.mas = tt.output+"\n", tt.mas
			if !tt.sleepDisabled {
				f.pmsetSleep = " SleepDisabled\t0\n"
			}
			if tt.protect {
				f.files[filepath.Join(testAmphetamineHome, "Library/Application Scripts/com.if.Amphetamine/powerProtect.scpt")] = amphetamineFileInfo{}
			}
			got := f.env.inspect().status
			if !got.Installed || !got.Running || got.AppPath != testAmphetamineApp || got.BundleID != "com.if.Amphetamine" ||
				got.Version != "5.3.2" || got.CheckedAt != f.now.UnixMilli() || got.AutomationError != "" {
				t.Fatalf("incorrect status metadata: %+v", got)
			}
			assertAmphetamineBool(t, got.AutomationAuthorized, true)
			assertAmphetamineBool(t, got.SystemSleepDisabled, tt.sleepDisabled)
			if got.SessionActive != tt.active || got.SessionRemainingSec != tt.remaining || got.SessionIsTrigger != tt.trigger ||
				got.ClosedDisplayEnabled != tt.closed || got.DisplaySleepAllowed != tt.display {
				t.Fatalf("incorrect session fields: %+v", got)
			}
			if got.MasAvailable != tt.mas || got.PowerProtectInstalled != tt.protect ||
				!slices.Equal(got.ActiveAssertions, []string{strings.TrimSpace(testAmphetamineAssert)}) {
				t.Fatalf("incorrect host probe fields: %+v", got)
			}
			var wantWarnings []string
			if tt.warned {
				wantWarnings = []string{amphetamineTriggerWarning}
			}
			if !slices.Equal(got.Warnings, wantWarnings) {
				t.Fatalf("warnings = %q, want %q", got.Warnings, wantWarnings)
			}
			f.expectScript("")
			if f.openCalls != 0 {
				t.Fatalf("read path opened Amphetamine")
			}
		})
	}
}

func TestAmphetamineInstallAndProcessFallbacks(t *testing.T) {
	for _, tt := range []struct{ name, path string }{
		{"system", testAmphetamineApp},
		{"user", testAmphetamineHome + "/Applications/Amphetamine.app"},
		{"spotlight", "/Volumes/External Apps/Amphetamine.app"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.files = map[string]amphetamineFileInfo{tt.path: {dir: true}}
			f.readyOnProbe = 0
			f.psOut = "  88 /Applications/Other.app/Contents/MacOS/Other\n  " + strconv.Itoa(os.Getuid()) + "  " + tt.path + "/Contents/MacOS/Amphetamine\n"
			f.spotlight = "relative.app\n/Volumes/Missing/Amphetamine.app\n" + tt.path + "\n"
			got := f.env.inspect().status
			if !got.Installed || !got.Running || got.AppPath != tt.path || got.Version != "5.3.2" {
				t.Fatalf("fallback status: %+v", got)
			}
			wantCalls := [][]string{
				{"/usr/libexec/PlistBuddy", "-c", "Print :CFBundleShortVersionString", tt.path + "/Contents/Info.plist"},
				testAmphetamineProcessProbe(),
			}
			if tt.name == "spotlight" {
				wantCalls = append([][]string{{"/usr/bin/mdfind", "kMDItemCFBundleIdentifier == 'com.if.Amphetamine'"}}, wantCalls...)
			}
			if len(f.calls) != len(wantCalls)+3 || !reflect.DeepEqual(f.calls[:len(wantCalls)], wantCalls) {
				t.Fatalf("probe order = %v, want prefix %v", f.calls, wantCalls)
			}
			f.expectScript("")
		})
	}
}

func TestAmphetamineProcessIdentity(t *testing.T) {
	const executable = testAmphetamineApp + "/Contents/MacOS/Amphetamine"
	uid := strconv.Itoa(os.Getuid())
	for _, tt := range []struct{ name, row string }{
		{"same_name", uid + " /tmp/Amphetamine"},
		{"bare_name", uid + " Amphetamine"},
		{"other_bundle", uid + " /tmp/Amphetamine.app/Contents/MacOS/Amphetamine"},
		{"other_user", strconv.Itoa(os.Getuid()+1) + " " + executable},
		{"helper", uid + " " + executable + " Helper"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.readyOnProbe, f.psOut = 0, tt.row+"\n"
			for _, status := range []AmphetamineStatus{f.env.inspect().status, f.env.diagnose().Status} {
				if !status.Installed || status.Running || status.AutomationAuthorized != nil || status.SessionRemainingSec != -3 {
					t.Fatalf("accepted unrelated process %q: %+v", tt.row, status)
				}
			}
			f.noScriptOrOpen()
		})
	}
}

func TestAmphetaminePlistBuddy(t *testing.T) {
	env := localAmphetamineEnv()
	version, err := env.readPlist("/System/Library/CoreServices/SystemVersion.plist", "ProductVersion")
	if err != nil || strings.TrimSpace(version) == "" {
		t.Fatalf("system ProductVersion = %q, %v", version, err)
	}
	path := filepath.Join(t.TempDir(), "Test Preferences.plist")
	const prefs = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Allow Closed-Display Sleep</key><integer>0</integer>
<key>Allow Display Sleep</key><integer>1</integer>
</dict></plist>`
	if err := os.WriteFile(path, []byte(prefs), 0600); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"Allow Closed-Display Sleep": "0", "Allow Display Sleep": "1"} {
		got, err := env.readPlist(path, key)
		if err != nil || strings.TrimSpace(got) != want {
			t.Fatalf("PlistBuddy %q returned %q, %v, want %q", key, got, err, want)
		}
	}
	withPrefix := strings.Replace(prefs, "<dict>", "<dict><key>Allow</key><integer>1</integer>", 1)
	if err := os.WriteFile(path, []byte(withPrefix), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := env.readPlist(path, "Allow Closed-Display Sleep")
	if err != nil || strings.TrimSpace(got) != "0" {
		t.Fatalf("short key shadowed full preference: %q, %v", got, err)
	}
}

func TestAmphetamineInvalidPreferences(t *testing.T) {
	for _, tt := range []struct {
		name            string
		prefs           map[string]string
		err             error
		closed, display bool
	}{
		{"corrupt", nil, errors.New("invalid property list"), false, false},
		{"missing", nil, fs.ErrNotExist, false, false},
		{"invalid_booleans", map[string]string{"Allow Closed-Display Sleep": "unknown", "Allow Display Sleep": "2"}, nil, false, false},
		{"only_display", map[string]string{"Allow Display Sleep": "true"}, nil, false, true},
		{"only_closed", map[string]string{"Allow Closed-Display Sleep": "0"}, nil, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.readyOnProbe, f.prefs, f.plistErr = 0, tt.prefs, tt.err
			got := f.env.inspect().status
			if got.ClosedDisplayEnabled != tt.closed || got.DisplaySleepAllowed != tt.display ||
				got.Running || got.AutomationAuthorized != nil || got.SessionRemainingSec != -3 || len(got.Warnings) != 0 {
				t.Fatalf("unexpected defaults: %+v", got)
			}
			f.noScriptOrOpen()
		})
	}
}

func TestAmphetamineInspectAndDiagnoseStopped(t *testing.T) {
	f := newAmphetamineFake(t)
	f.readyOnProbe = 0
	f.prefs = map[string]string{"Allow Closed-Display Sleep": "0\n", "Allow Display Sleep": "1"}
	status := f.env.inspect().status
	report := f.env.diagnose()
	for _, got := range []AmphetamineStatus{status, report.Status} {
		if !got.Installed || got.Running || got.AutomationAuthorized != nil || got.AutomationError != "" ||
			got.SessionActive || got.SessionRemainingSec != -3 || got.SessionIsTrigger ||
			!got.ClosedDisplayEnabled || !got.DisplaySleepAllowed || len(got.Warnings) != 0 {
			t.Fatalf("stopped status: %+v", got)
		}
	}
	if report.Checks[2].Level != "info" || !strings.Contains(report.Checks[2].Detail, "未发送 AppleScript") ||
		!strings.Contains(report.Checks[3].Detail, "合盖不休眠已开启") {
		t.Fatalf("stopped report: %+v", report)
	}
	wantCalls := [][]string{
		{"/usr/libexec/PlistBuddy", "-c", "Print :CFBundleShortVersionString", testAmphetamineApp + "/Contents/Info.plist"},
		testAmphetamineProcessProbe(),
		{"/usr/libexec/PlistBuddy", "-c", "Print :Allow Closed-Display Sleep", testAmphetaminePrefs},
		{"/usr/libexec/PlistBuddy", "-c", `Print ":Allow Closed-Display Sleep"`, testAmphetaminePrefs},
		{"/usr/libexec/PlistBuddy", "-c", "Print :Allow Display Sleep", testAmphetaminePrefs},
		{"/usr/libexec/PlistBuddy", "-c", `Print ":Allow Display Sleep"`, testAmphetaminePrefs},
		{"/usr/bin/pmset", "-g"},
		{"/usr/bin/pmset", "-g", "assertions"},
	}
	if !reflect.DeepEqual(f.calls, append(wantCalls, wantCalls...)) {
		t.Fatalf("unexpected stopped probes: %v", f.calls)
	}

	f.prefs["Allow Closed-Display Sleep"] = "true"
	f.prefs["Allow Display Sleep"] = "false"
	got := f.env.inspect().status
	if got.ClosedDisplayEnabled || got.DisplaySleepAllowed {
		t.Fatalf("opposite defaults: %+v", got)
	}
	f.plistErr = fs.ErrPermission
	got = f.env.inspect().status
	if got.ClosedDisplayEnabled || got.DisplaySleepAllowed || len(got.Warnings) != 0 {
		t.Fatalf("unreadable defaults: %+v", got)
	}
	f.noScriptOrOpen()
}

func TestAmphetamineUninstalled(t *testing.T) {
	f := newAmphetamineFake(t)
	delete(f.files, testAmphetamineApp)
	got := f.env.inspect().status
	if got.Installed || got.AppPath != "" || got.Version != "" || got.BundleID != "com.if.Amphetamine" ||
		got.Running || got.SessionActive || got.SessionRemainingSec != -3 || got.AutomationAuthorized != nil {
		t.Fatalf("uninstalled status: %+v", got)
	}
	if len(f.calls) != 3 || f.calls[0][0] != "/usr/bin/mdfind" || f.calls[1][0] != "/usr/bin/pmset" || f.calls[2][0] != "/usr/bin/pmset" {
		t.Fatalf("unexpected uninstalled probes: %v", f.calls)
	}
	got, err := f.env.start(AmphetamineStartOptions{})
	assertAmphetamineError(t, err, "未安装 Amphetamine")
	if got.Installed || got.CheckedAt != f.now.UnixMilli() || got.SessionRemainingSec != -3 {
		t.Fatalf("missing installation event: %+v", got)
	}
	_, err = f.env.stop()
	assertAmphetamineError(t, err, "未安装 Amphetamine")
	_, err = f.env.setClosedDisplay(true)
	assertAmphetamineError(t, err, "未安装 Amphetamine")
	_, err = f.env.setDisplaySleep(false)
	assertAmphetamineError(t, err, "未安装 Amphetamine")
	assertAmphetamineError(t, f.env.open("app"), "未安装 Amphetamine")
	f.noScriptOrOpen()
}

func TestAmphetamineStart(t *testing.T) {
	for _, tt := range []struct {
		name         string
		opts         AmphetamineStartOptions
		startCommand string
		modeCommand  string
		ready        int
		scriptReply  string
		remaining    int
	}{
		{"indefinite_running", AmphetamineStartOptions{0, true, true},
			"start new session with options {duration:0, interval:0, displaySleepAllowed:true}", "enable closed display mode", 1, "true|0|false|true|true", 0},
		{"timed_running", AmphetamineStartOptions{30, false, false},
			"start new session with options {duration:30, interval:minutes, displaySleepAllowed:false}", "disable closed display mode", 1, "true|1800|false|false|false", 1800},
		{"launch_timed_max", AmphetamineStartOptions{1440, true, false},
			"start new session with options {duration:1440, interval:minutes, displaySleepAllowed:true}", "disable closed display mode", 4, "true|86400|false|false|true", 86400},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.readyOnProbe, f.scriptOut = tt.ready, tt.scriptReply
			got, err := f.env.start(tt.opts)
			if err != nil || !got.Running || !got.SessionActive || got.SessionRemainingSec != tt.remaining ||
				got.ClosedDisplayEnabled != tt.opts.ClosedDisplayMode || got.DisplaySleepAllowed != tt.opts.AllowDisplaySleep {
				t.Fatalf("start = %+v, %v", got, err)
			}
			f.expectScript("if (session is active) then\n    " + tt.modeCommand +
				"\nelse\n    " + tt.startCommand + "\n    " + tt.modeCommand + "\nend if\n")
			if tt.ready == 1 {
				if f.openCalls != 0 || f.elapsed != 0 || f.probeCount != 1 {
					t.Fatalf("running start opened or waited: %v", f.calls)
				}
				return
			}
			want := [][]string{
				{"/usr/libexec/PlistBuddy", "-c", "Print :CFBundleShortVersionString", testAmphetamineApp + "/Contents/Info.plist"},
				testAmphetamineProcessProbe(),
				{"/usr/bin/open", "-g", "-b", "com.if.Amphetamine"},
				testAmphetamineProcessProbe(), testAmphetamineProcessProbe(), testAmphetamineProcessProbe(),
			}
			if f.openCalls != 1 || f.elapsed != 500*time.Millisecond || f.probeCount != 4 ||
				!reflect.DeepEqual(f.calls[:len(want)], want) || f.calls[len(want)][0] != "/usr/bin/osascript" {
				t.Fatalf("launch ordering or polling: elapsed %v, calls %v", f.elapsed, f.calls)
			}
		})
	}
}

func TestAmphetamineStartPreservesExternalSession(t *testing.T) {
	for _, tt := range []struct {
		name, mode, reply        string
		remaining                int
		closed, trigger, display bool
	}{
		{"timed", "enable closed display mode", "true|341|false|true|false", 341, true, false, false},
		{"trigger_at_launch", "disable closed display mode", "true|-1|true|false|true", -1, false, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			if tt.trigger {
				f.readyOnProbe = 2
			}
			f.scriptOut = tt.reply
			opts := AmphetamineStartOptions{DurationMinutes: 60, AllowDisplaySleep: !tt.display, ClosedDisplayMode: tt.closed}
			got, err := f.env.start(opts)
			if err != nil || !got.SessionActive || got.SessionRemainingSec != tt.remaining || got.SessionIsTrigger != tt.trigger ||
				got.ClosedDisplayEnabled != tt.closed || got.DisplaySleepAllowed != tt.display || got.CheckedAt != f.now.UnixMilli() {
				t.Fatalf("lost external session: %+v, %v", got, err)
			}
			if tt.trigger && (f.openCalls != 1 || !slices.Contains(got.Warnings, amphetamineTriggerWarning)) {
				t.Fatalf("launch did not preserve Trigger: %+v, opens=%d", got, f.openCalls)
			}
			// The active arm must contain exactly the mode switch. The only
			// session creation command belongs to the inactive arm.
			f.expectScript("if (session is active) then\n    " + tt.mode +
				"\nelse\n    start new session with options {duration:60, interval:minutes, displaySleepAllowed:" +
				strconv.FormatBool(opts.AllowDisplaySleep) + "}\n    " + tt.mode + "\nend if\n")
		})
	}
}

func TestAmphetamineStopAndSet(t *testing.T) {
	for _, tt := range []struct {
		name, command, reply string
		call                 func(amphetamineEnv) (AmphetamineStatus, error)
		active, closed, disp bool
	}{
		{"stop", "end session", "false|-3|false|false|true", amphetamineEnv.stop, false, false, true},
		{"enable_closed", "enable closed display mode", "true|0|false|true|true",
			func(env amphetamineEnv) (AmphetamineStatus, error) { return env.setClosedDisplay(true) }, true, true, true},
		{"disable_closed", "disable closed display mode", "true|0|false|false|true",
			func(env amphetamineEnv) (AmphetamineStatus, error) { return env.setClosedDisplay(false) }, true, false, true},
		{"allow_display", "allow display sleep", "true|0|false|true|true",
			func(env amphetamineEnv) (AmphetamineStatus, error) { return env.setDisplaySleep(true) }, true, true, true},
		{"prevent_display", "prevent display sleep", "true|0|false|true|false",
			func(env amphetamineEnv) (AmphetamineStatus, error) { return env.setDisplaySleep(false) }, true, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.scriptOut = tt.reply
			got, err := tt.call(f.env)
			if err != nil || !got.Running || got.SessionActive != tt.active || got.ClosedDisplayEnabled != tt.closed ||
				got.DisplaySleepAllowed != tt.disp || got.SessionRemainingSec != map[bool]int{true: 0, false: -3}[tt.active] {
				t.Fatalf("%s = %+v, %v", tt.name, got, err)
			}
			command := tt.command + "\n"
			if tt.name != "stop" {
				command = testAmphetamineSessionGuard + command
			}
			f.expectScript(command)
			if f.openCalls != 0 {
				t.Fatalf("control unexpectedly opened Amphetamine")
			}
		})
	}
}

func TestAmphetamineSetAfterSessionExpiry(t *testing.T) {
	for _, tt := range []struct {
		name, command string
		set           func(amphetamineEnv) (AmphetamineStatus, error)
	}{
		{"closed_display", "enable closed display mode", func(env amphetamineEnv) (AmphetamineStatus, error) { return env.setClosedDisplay(true) }},
		{"display_sleep", "prevent display sleep", func(env amphetamineEnv) (AmphetamineStatus, error) { return env.setDisplaySleep(false) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.scriptOut = "__NO_SESSION__\n"
			f.env.run = func(ctx context.Context, path string, args ...string) (string, error) {
				out, err := f.run(ctx, path, args...)
				if path == "/usr/bin/osascript" {
					f.scriptOut = "false|-3|false|false|true"
				}
				return out, err
			}
			got, err := tt.set(f.env)
			assertAmphetamineError(t, err, "当前没有活跃的 Amphetamine 会话，未修改全局默认偏好")
			assertAmphetamineBool(t, got.AutomationAuthorized, true)
			if !got.Running || got.SessionActive || got.SessionRemainingSec != -3 || got.ClosedDisplayEnabled ||
				!got.DisplaySleepAllowed || got.CheckedAt != f.now.UnixMilli() || got.AutomationError != "" ||
				f.probeCount != 2 || f.openCalls != 0 {
				t.Fatalf("expected fresh inactive state with original defaults: %+v, calls %v", got, f.calls)
			}
			f.expectScript(testAmphetamineSessionGuard+tt.command+"\n", "")
		})
	}
}

func TestAmphetamineSessionRecheck(t *testing.T) {
	for _, tt := range []struct {
		name, reply string
		err         error
	}{
		{"trigger_restarted", "true|-1|true|false|true", nil},
		{"recheck_failed", "", context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.scriptOut = "__NO_SESSION__"
			f.env.run = func(ctx context.Context, path string, args ...string) (string, error) {
				out, err := f.run(ctx, path, args...)
				if path == "/usr/bin/osascript" {
					f.scriptOut, f.scriptErr = tt.reply, tt.err
				}
				return out, err
			}
			got, err := f.env.setClosedDisplay(false)
			if !errors.Is(err, errAmphetamineNoSession) {
				t.Fatalf("lost session guard error: %v", err)
			}
			f.expectScript(testAmphetamineSessionGuard+"disable closed display mode\n", "")
			if tt.err != nil {
				if !errors.Is(err, tt.err) || !reflect.DeepEqual(got, AmphetamineStatus{}) {
					t.Fatalf("unconfirmed refresh broadcast: %+v, %v", got, err)
				}
			} else if !got.SessionActive || !got.SessionIsTrigger || got.SessionRemainingSec != -1 || got.CheckedAt != f.now.UnixMilli() {
				t.Fatalf("lost restarted Trigger: %+v", got)
			}
		})
	}
}

func TestAmphetamineUnknownSessionState(t *testing.T) {
	for _, tt := range []struct {
		name, output string
		cause        error
		message      string
	}{
		{"timeout", "", context.DeadlineExceeded, "context deadline exceeded"},
		{"unknown_error", "event failed", errors.New("exit status 1"), "event failed"},
		{"invalid_format", "true|12", nil, "会话状态格式无效"},
		{"invalid_value", "true|oops|false|true|true", nil, "会话状态值无效"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.scriptOut, f.scriptErr = tt.output, tt.cause
			check := func(got AmphetamineStatus, err error) {
				t.Helper()
				assertAmphetamineError(t, err, tt.message)
				if tt.cause != nil && !errors.Is(err, tt.cause) {
					t.Fatalf("lost cause: %v", err)
				}
				if got.CheckedAt != 0 || !reflect.DeepEqual(got, AmphetamineStatus{}) {
					t.Fatalf("unknown result could overwrite last confirmed status: %+v", got)
				}
			}
			probe := f.env.inspect()
			check(probe.result())
			if report := probe.report(); report.Checks[2].Level != "warn" || !strings.Contains(report.Checks[3].Detail, "无法确认") {
				t.Fatalf("lost partial diagnostics: %+v", report)
			}
			check(f.env.start(AmphetamineStartOptions{}))
			check(f.env.stop())
			check(f.env.setClosedDisplay(true))
			check(f.env.setDisplaySleep(false))
			if f.openCalls != 0 || f.probeCount != 9 {
				t.Fatalf("unexpected control probes: %v", f.calls)
			}
		})
	}
}

func TestAmphetamineConcurrentControls(t *testing.T) {
	controls := []func(amphetamineEnv) (AmphetamineStatus, error){
		func(env amphetamineEnv) (AmphetamineStatus, error) { return env.start(AmphetamineStartOptions{}) },
		amphetamineEnv.stop,
		func(env amphetamineEnv) (AmphetamineStatus, error) { return env.setClosedDisplay(true) },
		func(env amphetamineEnv) (AmphetamineStatus, error) { return env.setDisplaySleep(false) },
	}
	var ready, done sync.WaitGroup
	var inFlight atomic.Int32
	start := make(chan struct{})
	ready.Add(len(controls))
	done.Add(len(controls))
	for _, control := range controls {
		// Each public entry point builds its own environment. The lock must span
		// the first installation probe through the final status timestamp.
		f := newAmphetamineFake(t)
		env := f.env
		env.stat = func(path string) (fs.FileInfo, error) {
			if path == testAmphetamineApp {
				if inFlight.Add(1) != 1 {
					t.Error("concurrent control entered before the previous snapshot finished")
				}
				if amphetamineControlMu.TryLock() {
					amphetamineControlMu.Unlock()
					t.Error("control started without the shared lock")
				}
			}
			return f.env.stat(path)
		}
		env.now = func() time.Time {
			if inFlight.Add(-1) != 0 {
				t.Error("control overlapped another snapshot")
			}
			return f.now
		}
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			got, err := control(env)
			if err != nil || got.CheckedAt != f.now.UnixMilli() || f.probeCount != 1 {
				t.Errorf("concurrent control = %+v, %v, probes = %d", got, err, f.probeCount)
			}
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
	if inFlight.Load() != 0 {
		t.Fatal("control snapshot did not finish")
	}
}

func TestAmphetamineControlsWhenStopped(t *testing.T) {
	f := newAmphetamineFake(t)
	f.readyOnProbe = 0
	got, err := f.env.stop()
	if err != nil || !got.Installed || got.Running || got.SessionActive || got.SessionRemainingSec != -3 ||
		got.AutomationAuthorized != nil || got.CheckedAt != f.now.UnixMilli() {
		t.Fatalf("stop inactive = %+v, %v", got, err)
	}
	got, err = f.env.setClosedDisplay(true)
	assertAmphetamineError(t, err, "Amphetamine 未运行")
	if got.CheckedAt != f.now.UnixMilli() || got.Running || got.SessionRemainingSec != -3 {
		t.Fatalf("missing stopped event: %+v", got)
	}
	_, err = f.env.setDisplaySleep(true)
	assertAmphetamineError(t, err, "Amphetamine 未运行")
	f.noScriptOrOpen()
}

func TestAmphetamineLaunchFailures(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		f := newAmphetamineFake(t)
		f.readyOnProbe = 0
		got, err := f.env.start(AmphetamineStartOptions{})
		assertAmphetamineError(t, err, "等待 Amphetamine 进程启动超时")
		if got.CheckedAt != f.now.Add(6*time.Second).UnixMilli() || got.Running || got.AutomationAuthorized != nil || !slices.Contains(got.Warnings, err.Error()) {
			t.Fatalf("launch timeout status: %+v", got)
		}
		// Initial probe, 24 launch polls, and a final check before broadcasting.
		if f.elapsed != 6*time.Second || f.openCalls != 1 || f.probeCount != 26 {
			t.Fatalf("timeout elapsed=%v opens=%d probes=%d", f.elapsed, f.openCalls, f.probeCount)
		}
		if !slices.Equal(f.calls[2], []string{"/usr/bin/open", "-g", "-b", "com.if.Amphetamine"}) {
			t.Fatalf("launch args: %q", f.calls[2])
		}
		for _, call := range f.calls {
			if call[0] == "/usr/bin/osascript" {
				t.Fatalf("sent AppleScript before process was ready")
			}
		}
	})
	t.Run("open_error", func(t *testing.T) {
		f := newAmphetamineFake(t)
		f.readyOnProbe, f.openErr = 0, errors.New("Launch Services error")
		got, err := f.env.start(AmphetamineStartOptions{})
		assertAmphetamineError(t, err, "无法启动 Amphetamine")
		if got.CheckedAt != f.now.UnixMilli() || got.Running || !got.Installed || !slices.Contains(got.Warnings, err.Error()) {
			t.Fatalf("failed launch status: %+v", got)
		}
		if f.probeCount != 2 || f.openCalls != 1 || !slices.Equal(f.calls[2], []string{"/usr/bin/open", "-g", "-b", "com.if.Amphetamine"}) ||
			!slices.Equal(f.calls[3], testAmphetamineProcessProbe()) {
			t.Fatalf("unexpected calls after failed launch: %v", f.calls)
		}
		for _, call := range f.calls[4:] {
			if call[0] != "/usr/libexec/PlistBuddy" && call[0] != "/usr/bin/pmset" {
				t.Fatalf("unexpected command after failed launch: %v", call)
			}
		}
	})
}

func TestAmphetamineAutomationDenial(t *testing.T) {
	const hint = "未获得 macOS 自动化权限，请在「系统设置 → 隐私与安全性 → 自动化」中允许 Hatch 控制 Amphetamine。"
	for _, tt := range []struct {
		name, output string
		err          error
	}{
		{"error_code", "execution error (-1743)", errors.New("exit status 1")},
		{"description", "Not authorized to send Apple events", nil},
		{"symbol", "", errors.New("errAEEventNotPermitted")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.scriptOut, f.scriptErr = tt.output, tt.err
			probe := f.env.inspect()
			got, err := probe.result()
			if err != nil {
				t.Fatalf("denial must remain visible as status: %v", err)
			}
			assertAmphetamineBool(t, got.AutomationAuthorized, false)
			assertAmphetamineBool(t, got.SystemSleepDisabled, true)
			if !got.Installed || !got.Running || got.Version != "5.3.2" || got.SessionActive || got.SessionRemainingSec != -3 ||
				!slices.Equal(got.ActiveAssertions, []string{strings.TrimSpace(testAmphetamineAssert)}) ||
				got.AutomationError != hint || !slices.Equal(got.Warnings, []string{hint}) {
				t.Fatalf("automation denial discarded status or guidance: %+v", got)
			}
			report := probe.report()
			if report.Checks[2].Level != "error" || report.Checks[2].Hint != hint ||
				!strings.Contains(report.Checks[3].Detail, "无法确认") {
				t.Fatalf("denied diagnostics: %+v", report)
			}
			f.expectScript("")
			checkDenied := func(status AmphetamineStatus, err error) {
				t.Helper()
				assertAmphetamineError(t, err, hint)
				assertAmphetamineBool(t, status.AutomationAuthorized, false)
				assertAmphetamineBool(t, status.SystemSleepDisabled, true)
				if !status.Running || !status.Installed || status.CheckedAt != f.env.now().UnixMilli() ||
					status.AutomationError != hint || !slices.Equal(status.Warnings, []string{hint}) ||
					!slices.Equal(status.ActiveAssertions, []string{strings.TrimSpace(testAmphetamineAssert)}) {
					t.Fatalf("incomplete denial event payload: %+v", status)
				}
			}
			// The first control request launches the app before macOS denies access.
			f.readyOnProbe = f.probeCount + 3
			checkDenied(f.env.start(AmphetamineStartOptions{}))
			if f.openCalls != 1 || f.elapsed != 250*time.Millisecond {
				t.Fatalf("expected one launch before denial: %v", f.calls)
			}
			checkDenied(f.env.stop())
			checkDenied(f.env.setClosedDisplay(true))
			checkDenied(f.env.setDisplaySleep(true))
		})
	}
}

func TestAmphetamineProbeFailureAndProcessExit(t *testing.T) {
	t.Run("unknown_process", func(t *testing.T) {
		f := newAmphetamineFake(t)
		f.readyOnProbe, f.psErr = 0, context.DeadlineExceeded
		probe := f.env.inspect()
		if probe.status.AutomationAuthorized != nil || len(probe.status.Warnings) != 1 ||
			probe.report().Checks[1].Level != "warn" {
			t.Fatalf("process probe did not report uncertainty: %+v", probe)
		}
		got, err := probe.result()
		if !errors.Is(err, context.DeadlineExceeded) || !reflect.DeepEqual(got, AmphetamineStatus{}) {
			t.Fatalf("unknown process returned as stopped: %+v, %v", got, err)
		}
		got, err = f.env.stop()
		if !errors.Is(err, context.DeadlineExceeded) || !reflect.DeepEqual(got, AmphetamineStatus{}) {
			t.Fatalf("unknown process produced a change event: %+v, %v", got, err)
		}
		f.noScriptOrOpen()
	})
	t.Run("exited_after_probe", func(t *testing.T) {
		f := newAmphetamineFake(t)
		f.scriptOut = "not-running\n"
		f.prefs["Allow Closed-Display Sleep"] = "false"
		got := f.env.inspect().status
		if got.Running || got.AutomationAuthorized != nil || got.SessionActive || got.SessionRemainingSec != -3 ||
			!got.ClosedDisplayEnabled || f.openCalls != 0 {
			t.Fatalf("exited status: %+v", got)
		}
		f.expectScript("")
	})
	t.Run("invalid_combined_reply", func(t *testing.T) {
		f := newAmphetamineFake(t)
		f.scriptOut = "true|50|false|true|unknown"
		got := f.env.inspect().status
		if got.AutomationAuthorized != nil || got.SessionActive || got.SessionRemainingSec != -3 ||
			got.ClosedDisplayEnabled || len(got.Warnings) != 1 || !strings.Contains(got.AutomationError, "会话状态值无效") {
			t.Fatalf("invalid reply polluted status: %+v", got)
		}
	})
	t.Run("session_ended_during_query", func(t *testing.T) {
		f := newAmphetamineFake(t)
		f.scriptOut = "true|-3|false|true|false"
		got := f.env.inspect().status
		assertAmphetamineBool(t, got.AutomationAuthorized, true)
		if got.SessionActive || got.SessionRemainingSec != -3 || !got.ClosedDisplayEnabled ||
			len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "会话状态发生变化") {
			t.Fatalf("contradictory session: %+v", got)
		}
		f.expectScript("")
	})
	t.Run("automation_timeout", func(t *testing.T) {
		f := newAmphetamineFake(t)
		f.scriptOut, f.scriptErr = "", context.DeadlineExceeded
		got := f.env.inspect().status
		if !got.Running || got.AutomationAuthorized != nil || len(got.Warnings) != 1 ||
			!strings.Contains(got.AutomationError, context.DeadlineExceeded.Error()) {
			t.Fatalf("timeout incorrectly inferred authorization: %+v", got)
		}
		got, err := f.env.stop()
		if !errors.Is(err, context.DeadlineExceeded) || !reflect.DeepEqual(got, AmphetamineStatus{}) {
			t.Fatalf("control timeout = %+v, %v", got, err)
		}
	})
	t.Run("exited_during_control", func(t *testing.T) {
		f := newAmphetamineFake(t)
		f.env.run = func(ctx context.Context, path string, args ...string) (string, error) {
			if path == "/usr/bin/osascript" {
				f.readyOnProbe = 0
				f.scriptErr = errors.New("application quit")
			}
			return f.run(ctx, path, args...)
		}
		got, err := f.env.setClosedDisplay(true)
		assertAmphetamineError(t, err, "application quit")
		if got.Running || got.CheckedAt != f.now.UnixMilli() || got.AutomationAuthorized != nil ||
			got.AutomationError != err.Error() || f.probeCount != 2 || f.openCalls != 0 {
			t.Fatalf("stale control snapshot: %+v, calls %v", got, f.calls)
		}
		f.expectScript(testAmphetamineSessionGuard + "enable closed display mode\n")
	})
}

func TestAmphetaminePMSetFailures(t *testing.T) {
	for _, tt := range []struct {
		name                    string
		sleepErr, assertionsErr error
	}{
		{"sleep", context.DeadlineExceeded, nil},
		{"assertions", nil, fs.ErrPermission},
		{"both", fs.ErrPermission, context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			// Even parseable partial output must be ignored after a failed command.
			f.sleepErr, f.assertionsErr = tt.sleepErr, tt.assertionsErr
			report := f.env.diagnose()
			got, item := report.Status, report.Checks[4]
			if !got.Running || !got.SessionActive || !got.ClosedDisplayEnabled || item.ID != "pmset" || item.Level != "warn" {
				t.Fatalf("degraded diagnostics: %+v", report)
			}
			if tt.sleepErr != nil {
				if got.SystemSleepDisabled != nil || !strings.Contains(item.Detail, "无法读取 pmset 的 SleepDisabled") {
					t.Fatalf("failed SleepDisabled probe: %+v", report)
				}
			} else {
				assertAmphetamineBool(t, got.SystemSleepDisabled, true)
			}
			if tt.assertionsErr != nil {
				if report.RawAssertions != "" || len(got.ActiveAssertions) != 0 || !strings.Contains(item.Detail, "无法读取 pmset 活跃断言") {
					t.Fatalf("failed assertions probe: %+v", report)
				}
			} else if report.RawAssertions != testAmphetamineRaw || !slices.Equal(got.ActiveAssertions, []string{strings.TrimSpace(testAmphetamineAssert)}) {
				t.Fatalf("lost independent assertions: %+v", report)
			}
			f.expectScript("")
		})
	}
}

func TestAmphetamineDiagnose(t *testing.T) {
	f := newAmphetamineFake(t)
	f.files[testAmphetamineHome+"/Library/Application Scripts/com.if.Amphetamine/powerProtect.scpt"] = amphetamineFileInfo{}
	f.files["/private/etc/sudoers.d/amphetamine_PowerProtect"] = amphetamineFileInfo{}
	report := f.env.diagnose()
	if report.RawAssertions != testAmphetamineRaw || report.CheckedAt != f.now.UnixMilli() ||
		report.Status.CheckedAt != report.CheckedAt || !report.Status.PowerProtectInstalled {
		t.Fatalf("diagnostic report metadata: %+v", report)
	}
	want := []struct{ id, detail string }{
		{"install", "/Applications/Amphetamine.app（版本 5.3.2）"},
		{"process", "Amphetamine 正在运行"},
		{"automation", "AppleScript 查询已成功"},
		{"session", "会话正在运行。合盖不休眠已开启"},
		{"pmset", "SleepDisabled = true。检测到 1 条 Amphetamine 断言"},
		{"power_protect", "已检测到 Power Protect 脚本。已检测到对应的 sudoers 条目"},
	}
	if len(report.Checks) != len(want) {
		t.Fatalf("diagnostic checks: %+v", report.Checks)
	}
	for i, row := range want {
		got := report.Checks[i]
		if got.ID != row.id || got.Label == "" || got.Level != "ok" || !strings.Contains(got.Detail, row.detail) {
			t.Errorf("check %d = %+v, want %q and %q", i, got, row.id, row.detail)
		}
	}
	f.expectScript("")
	if f.openCalls != 0 {
		t.Fatalf("diagnosis opened Amphetamine")
	}
}

func TestAmphetaminePowerProtectRestricted(t *testing.T) {
	for _, tt := range []struct {
		name, detail string
		script       bool
	}{
		{"script_present", "已检测到 Power Protect 脚本", true},
		{"script_missing", "未检测到 Power Protect 脚本", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAmphetamineFake(t)
			f.readyOnProbe = 0
			if tt.script {
				f.files[testAmphetamineHome+"/Library/Application Scripts/com.if.Amphetamine/powerProtect.scpt"] = amphetamineFileInfo{}
			}
			for _, name := range []string{"amphetamine_powerProtect", "amphetamine_PowerProtect"} {
				path := "/private/etc/sudoers.d/" + name
				f.fileErrors[path] = &os.PathError{Op: "stat", Path: path, Err: syscall.EACCES}
			}
			report := f.env.diagnose()
			item := report.Checks[5]
			if report.Status.PowerProtectInstalled != tt.script || item.ID != "power_protect" || item.Level != "warn" ||
				!strings.Contains(item.Detail, tt.detail) || !strings.Contains(item.Detail, "权限受限") ||
				!strings.Contains(item.Hint, "插拔电源") || !strings.Contains(item.Hint, "避免将仍在运行的 Mac 放入包内") {
				t.Fatalf("restricted Power Protect result: %+v", report)
			}
			f.noScriptOrOpen()
		})
	}
}

func TestAmphetamineOpenActions(t *testing.T) {
	for _, tt := range []struct {
		action string
		args   []string
	}{
		{"app", []string{"-b", "com.if.Amphetamine"}},
		{"store", []string{"https://apps.apple.com/app/amphetamine/id937984704"}},
		{"automation_settings", []string{"x-apple.systempreferences:com.apple.preference.security?Privacy_Automation"}},
		{"power_protect_docs", []string{"https://github.com/x74353/Amphetamine-Power-Protect"}},
	} {
		t.Run(tt.action, func(t *testing.T) {
			f := newAmphetamineFake(t)
			if err := f.env.open(tt.action); err != nil {
				t.Fatal(err)
			}
			want := [][]string{append([]string{"/usr/bin/open"}, tt.args...)}
			if !reflect.DeepEqual(f.calls, want) {
				t.Fatalf("action calls = %v, want %v", f.calls, want)
			}
			wantStats := 0
			if tt.action == "app" {
				wantStats = 1
			}
			if len(f.stats) != wantStats {
				t.Fatalf("unexpected install lookup: %v", f.stats)
			}
		})
	}
}

func TestAmphetamineRejectsInvalidInputs(t *testing.T) {
	f := newAmphetamineFake(t)
	for _, duration := range []int{-1, 1441} {
		_, err := f.env.start(AmphetamineStartOptions{DurationMinutes: duration})
		assertAmphetamineError(t, err, "会话时长必须为 0 至 1440 分钟")
	}
	assertAmphetamineError(t, f.env.open("exec:rm"), "非法")
	if len(f.calls) != 0 || len(f.stats) != 0 {
		t.Fatalf("invalid arguments invoked probes: calls=%v stats=%v", f.calls, f.stats)
	}
}
