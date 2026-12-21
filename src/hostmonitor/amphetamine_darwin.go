package hostmonitor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const AmphetamineBundleID = "com.if.Amphetamine"

const (
	amphetamineCommandTimeout = 5 * time.Second
	amphetamineLaunchTimeout  = 6 * time.Second
	amphetaminePollInterval   = 250 * time.Millisecond
	amphetamineNotRunning     = "Amphetamine 未运行，请先打开 Amphetamine。"
	amphetamineNotInstalled   = "未安装 Amphetamine，请先从 Mac App Store 安装。"
	amphetamineAutomationHint = "未获得 macOS 自动化权限，请在「系统设置 → 隐私与安全性 → 自动化」中允许 Hatch 控制 Amphetamine。"
	amphetamineTriggerWarning = "当前为 Amphetamine Trigger 会话，结束会话后可能被 Trigger 自动重启。"
	amphetaminePowerHint      = "Apple Silicon Mac 插拔电源时可能中断合盖模式。合盖运行时请保持通风，避免将仍在运行的 Mac 放入包内。"
)

type AmphetamineStatus struct {
	Installed             bool     `json:"installed"`
	AppPath               string   `json:"appPath,omitempty"`
	Version               string   `json:"version,omitempty"`
	BundleID              string   `json:"bundleId"`
	Running               bool     `json:"running"`
	AutomationAuthorized  *bool    `json:"automationAuthorized,omitempty"`
	AutomationError       string   `json:"automationError,omitempty"`
	SessionActive         bool     `json:"sessionActive"`
	SessionRemainingSec   int      `json:"sessionRemainingSec"` // 0: indefinite; -1: Trigger; -2: app- or date-based; -3: no session
	SessionIsTrigger      bool     `json:"sessionIsTrigger"`
	ClosedDisplayEnabled  bool     `json:"closedDisplayEnabled"`
	DisplaySleepAllowed   bool     `json:"displaySleepAllowed"`
	SystemSleepDisabled   *bool    `json:"systemSleepDisabled,omitempty"`
	ActiveAssertions      []string `json:"activeAssertions,omitempty"`
	PowerProtectInstalled bool     `json:"powerProtectInstalled"`
	MasAvailable          bool     `json:"masAvailable"`
	Warnings              []string `json:"warnings,omitempty"`
	CheckedAt             int64    `json:"checkedAt"`
}

type AmphetamineStartOptions struct {
	DurationMinutes   int  `json:"durationMinutes"` // 0: indefinite; 1–1440: timed
	AllowDisplaySleep bool `json:"allowDisplaySleep"`
	ClosedDisplayMode bool `json:"closedDisplayMode"`
}

type AmphetamineCheckItem struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

type AmphetamineDebugReport struct {
	Status        AmphetamineStatus      `json:"status"`
	Checks        []AmphetamineCheckItem `json:"checks"`
	RawAssertions string                 `json:"rawAssertions,omitempty"`
	CheckedAt     int64                  `json:"checkedAt"`
}

type amphetamineEnv struct {
	home    string
	run     func(context.Context, string, ...string) (string, error)
	stat    func(string) (fs.FileInfo, error)
	findCLI func(string) bool
	now     func() time.Time
	sleep   func(time.Duration)
}

// Serialize Hatch's control requests, including a possible launch and its first command.
var amphetamineControlMu sync.Mutex

func localAmphetamineEnv() amphetamineEnv {
	home, _ := os.UserHomeDir()
	env := amphetamineEnv{
		home: home,
		run: func(ctx context.Context, path string, args ...string) (string, error) {
			out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
			if ctx.Err() != nil {
				return string(out), ctx.Err()
			}
			return string(out), err
		},
		stat:  os.Stat,
		now:   time.Now,
		sleep: time.Sleep,
	}
	env.findCLI = func(name string) bool {
		// A login shell can execute user startup commands during a read-only check.
		dirs := []string{"/opt/homebrew/bin", "/usr/local/bin", "/opt/local/bin"}
		if home != "" {
			dirs = append(dirs, filepath.Join(home, ".local", "bin"))
		}
		if _, err := exec.LookPath(name); err == nil {
			return true
		}
		for _, dir := range dirs {
			if _, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
				return true
			}
		}
		return false
	}
	return env
}

func InspectAmphetamine() (AmphetamineStatus, error) {
	return localAmphetamineEnv().inspect().result()
}

func StartAmphetamine(opts AmphetamineStartOptions) (AmphetamineStatus, error) {
	return localAmphetamineEnv().start(opts)
}

func StopAmphetamine() (AmphetamineStatus, error) {
	return localAmphetamineEnv().stop()
}

func SetAmphetamineClosedDisplay(enabled bool) (AmphetamineStatus, error) {
	return localAmphetamineEnv().setClosedDisplay(enabled)
}

func SetAmphetamineDisplaySleep(allowed bool) (AmphetamineStatus, error) {
	return localAmphetamineEnv().setDisplaySleep(allowed)
}

func DiagnoseAmphetamine() (AmphetamineDebugReport, error) {
	return localAmphetamineEnv().diagnose(), nil
}

func OpenAmphetamineAction(action string) error {
	return localAmphetamineEnv().open(action)
}

func (env amphetamineEnv) command(parent context.Context, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, amphetamineCommandTimeout)
	defer cancel()
	return env.run(ctx, path, args...)
}

func (env amphetamineEnv) readPlist(path, key string) (string, error) {
	const tool = "/usr/libexec/PlistBuddy"
	ctx := context.Background()
	out, err := env.command(ctx, tool, "-c", "Print :"+key, path)
	// PlistBuddy can stop at the first space even inside a single argv element.
	// A successful lookup may be the shorter key, so confirm the full entry.
	if first, _, spaced := strings.Cut(key, " "); spaced && (err == nil || strings.Contains(out, `":`+first+`"`)) {
		return env.command(ctx, tool, "-c", `Print ":`+key+`"`, path)
	}
	return out, err
}

func (env amphetamineEnv) appPath() string {
	paths := []string{"/Applications/Amphetamine.app"}
	if env.home != "" {
		paths = append(paths, filepath.Join(env.home, "Applications", "Amphetamine.app"))
	}
	for _, path := range paths {
		if info, err := env.stat(path); err == nil && info.IsDir() {
			return path
		}
	}
	out, err := env.command(context.Background(), "/usr/bin/mdfind",
		"kMDItemCFBundleIdentifier == '"+AmphetamineBundleID+"'")
	if err == nil {
		for _, line := range strings.Split(out, "\n") {
			path := strings.TrimSpace(line)
			if filepath.IsAbs(path) && filepath.Ext(path) == ".app" {
				if info, err := env.stat(path); err == nil && info.IsDir() {
					return path
				}
			}
		}
	}
	return ""
}

func (env amphetamineEnv) running(ctx context.Context, appPath string) (bool, error) {
	uid := strconv.Itoa(os.Getuid())
	out, err := env.command(ctx, "/bin/ps", "-xww", "-U", uid, "-o", "uid=,comm=")
	if err != nil {
		return false, fmt.Errorf("无法检测 Amphetamine 进程：%w", err)
	}
	executable := filepath.Join(appPath, "Contents", "MacOS", "Amphetamine")
	for _, line := range strings.Split(out, "\n") {
		owner, name, ok := strings.Cut(strings.TrimSpace(line), " ")
		if ok && owner == uid && strings.TrimSpace(name) == executable {
			return true, nil
		}
	}
	return false, nil
}

func (env amphetamineEnv) baseStatus() AmphetamineStatus {
	path := env.appPath()
	status := AmphetamineStatus{
		AppPath: path, Installed: path != "", BundleID: AmphetamineBundleID, SessionRemainingSec: -3,
	}
	if status.Installed {
		if version, err := env.readPlist(filepath.Join(path, "Contents", "Info.plist"), "CFBundleShortVersionString"); err == nil {
			status.Version = strings.TrimSpace(version)
		}
	}
	return status
}

func (env amphetamineEnv) defaults(status *AmphetamineStatus) {
	if env.home == "" {
		return
	}
	path := filepath.Join(env.home, "Library", "Containers", AmphetamineBundleID, "Data", "Library", "Preferences", AmphetamineBundleID+".plist")
	if value, err := env.readPlist(path, "Allow Closed-Display Sleep"); err == nil {
		if allowed, ok := amphetamineBool(value); ok {
			status.ClosedDisplayEnabled = !allowed
		}
	}
	if value, err := env.readPlist(path, "Allow Display Sleep"); err == nil {
		status.DisplaySleepAllowed, _ = amphetamineBool(value)
	}
}

func amphetamineBool(value string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1":
		return true, true
	case "false", "0":
		return false, true
	default:
		return false, false
	}
}

const amphetamineStoppedReply = "not-running"
const amphetamineNoSessionReply = "__NO_SESSION__"
const amphetamineSessionGuard = `if not (session is active) then return "` + amphetamineNoSessionReply + `"
`

var errAmphetamineNoSession = errors.New("当前没有活跃的 Amphetamine 会话，未修改全局默认偏好。")

const amphetamineScriptHeader = `if application id "` + AmphetamineBundleID + `" is not running then return "` + amphetamineStoppedReply + `"
tell application id "` + AmphetamineBundleID + `"
`

const amphetamineQuery = `set activeFlag to (session is active)
set secondsLeft to (session time remaining)
set triggerFlag to (session is Trigger)
set closedFlag to (closed display mode enabled)
set displayFlag to (display sleep allowed)
return (activeFlag as text) & "|" & (secondsLeft as text) & "|" & (triggerFlag as text) & "|" & (closedFlag as text) & "|" & (displayFlag as text)
end tell`

// commands contains only fixed script fragments and validated values.
func (env amphetamineEnv) script(status *AmphetamineStatus, commands string) error {
	out, err := env.command(context.Background(), "/usr/bin/osascript", "-e", amphetamineScriptHeader+commands+amphetamineQuery)
	diagnostic := out
	if err != nil {
		diagnostic += " " + err.Error()
	}
	diagnostic = strings.ToLower(diagnostic)
	for _, denial := range []string{"-1743", "not authorized to send apple events", "erraeeventnotpermitted"} {
		if strings.Contains(diagnostic, denial) {
			authorized := false
			status.AutomationAuthorized = &authorized
			return errors.New(amphetamineAutomationHint)
		}
	}
	if err != nil {
		return fmt.Errorf("Amphetamine 自动化调用失败：%w（%s）", err, strings.TrimSpace(out))
	}
	out = strings.TrimSpace(out)
	if out == amphetamineStoppedReply {
		status.Running = false
		return nil
	}
	if out == amphetamineNoSessionReply && strings.HasPrefix(commands, amphetamineSessionGuard) {
		return errAmphetamineNoSession
	}
	fields := strings.Split(out, "|")
	if len(fields) != 5 {
		return errors.New("Amphetamine 返回的会话状态格式无效。")
	}
	active, activeOK := amphetamineBool(fields[0])
	remaining, remainingErr := strconv.Atoi(strings.TrimSpace(fields[1]))
	trigger, triggerOK := amphetamineBool(fields[2])
	closed, closedOK := amphetamineBool(fields[3])
	display, displayOK := amphetamineBool(fields[4])
	if !activeOK || remainingErr != nil || remaining < -3 || !triggerOK || !closedOK || !displayOK {
		return errors.New("Amphetamine 返回的会话状态值无效。")
	}
	authorized := true
	status.AutomationAuthorized = &authorized
	if active && remaining == -3 {
		active = false
		status.Warnings = append(status.Warnings, "读取期间 Amphetamine 会话状态发生变化，当前已无活动会话。")
	}
	status.SessionActive = active
	status.SessionRemainingSec = remaining
	status.SessionIsTrigger = trigger
	status.ClosedDisplayEnabled = closed
	status.DisplaySleepAllowed = display
	if trigger || remaining == -1 {
		status.Warnings = append(status.Warnings, amphetamineTriggerWarning)
	}
	return nil
}

type amphetamineProbe struct {
	status        AmphetamineStatus
	processErr    error
	sessionErr    error
	sleepErr      error
	assertionsErr error
	rawAssertions string
	helperDetail  string
	helperWarning bool
}

// Diagnostics can show partial results. Status consumers need a confirmed
// session state or an explicit automation denial.
func (probe amphetamineProbe) result() (AmphetamineStatus, error) {
	if probe.processErr != nil {
		return AmphetamineStatus{}, probe.processErr
	}
	if probe.sessionErr != nil && probe.status.AutomationAuthorized == nil {
		return AmphetamineStatus{}, probe.sessionErr
	}
	return probe.status, nil
}

func (env amphetamineEnv) inspect() amphetamineProbe {
	probe := amphetamineProbe{status: env.baseStatus()}
	status := &probe.status
	if status.Installed {
		status.Running, probe.processErr = env.running(context.Background(), status.AppPath)
		if probe.processErr != nil {
			status.Warnings = append(status.Warnings, probe.processErr.Error())
		}
		if status.Running {
			if err := env.script(status, ""); err != nil {
				probe.sessionErr = err
				status.AutomationError = err.Error()
				status.Warnings = append(status.Warnings, err.Error())
			}
		}
		if !status.Running {
			env.defaults(status)
		}
	}
	env.inspectSystem(&probe)
	return probe
}

func (env amphetamineEnv) inspectSystem(probe *amphetamineProbe) {
	status := &probe.status
	status.MasAvailable = env.findCLI("mas")

	ctx := context.Background()
	out, err := env.command(ctx, "/usr/bin/pmset", "-g")
	probe.sleepErr = err
	if err == nil {
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == "SleepDisabled" {
				if disabled, ok := amphetamineBool(fields[1]); ok {
					status.SystemSleepDisabled = &disabled
				}
				break
			}
		}
	}
	probe.rawAssertions, probe.assertionsErr = env.command(ctx, "/usr/bin/pmset", "-g", "assertions")
	if probe.assertionsErr == nil {
		for _, line := range strings.Split(probe.rawAssertions, "\n") {
			if strings.Contains(strings.ToLower(line), "amphetamine") {
				status.ActiveAssertions = append(status.ActiveAssertions, strings.TrimSpace(line))
			}
		}
	} else {
		probe.rawAssertions = ""
	}

	env.inspectPowerProtect(probe)
	status.CheckedAt = env.now().UnixMilli()
}

func (env amphetamineEnv) inspectPowerProtect(probe *amphetamineProbe) {
	probe.helperDetail = "未检测到 Power Protect 脚本。"
	probe.helperWarning = true
	if env.home != "" {
		path := filepath.Join(env.home, "Library", "Application Scripts", AmphetamineBundleID, "powerProtect.scpt")
		info, err := env.stat(path)
		switch {
		case err == nil && !info.IsDir():
			probe.status.PowerProtectInstalled = true
			probe.helperDetail = "已检测到 Power Protect 脚本。"
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			probe.helperDetail = "无法读取 Power Protect 脚本状态。"
		}
	}

	var found, restricted, unknown bool
	for _, name := range []string{"amphetamine_powerProtect", "amphetamine_PowerProtect"} {
		info, err := env.stat(filepath.Join("/private/etc/sudoers.d", name))
		switch {
		case err == nil && !info.IsDir():
			found = true
		case errors.Is(err, fs.ErrPermission):
			restricted = true
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			unknown = true
		}
	}
	switch {
	case found:
		probe.helperDetail += "已检测到对应的 sudoers 条目。"
		probe.helperWarning = !probe.status.PowerProtectInstalled
	case restricted:
		probe.helperDetail += "权限受限，无法确认 sudoers.d 条目。"
	case unknown:
		probe.helperDetail += "无法读取 sudoers.d 条目状态。"
	default:
		probe.helperDetail += "未检测到对应的 sudoers 条目。"
	}
}

func (env amphetamineEnv) diagnose() AmphetamineDebugReport {
	return env.inspect().report()
}

func (probe amphetamineProbe) report() AmphetamineDebugReport {
	status := probe.status
	install := AmphetamineCheckItem{ID: "install", Label: "应用安装", Level: "warn", Detail: "未检测到 Amphetamine。"}
	if status.Installed {
		install.Level, install.Detail = "ok", status.AppPath
		if status.Version != "" {
			install.Detail += "（版本 " + status.Version + "）"
		}
	}
	process := AmphetamineCheckItem{ID: "process", Label: "运行状态", Level: "info", Detail: "Amphetamine 未运行。"}
	switch {
	case probe.processErr != nil:
		process.Level, process.Detail = "warn", probe.processErr.Error()
	case status.Running:
		process.Level, process.Detail = "ok", "Amphetamine 正在运行。"
	}
	automation := AmphetamineCheckItem{ID: "automation", Label: "自动化权限", Level: "info", Detail: "应用未运行，未发送 AppleScript。"}
	switch {
	case status.AutomationAuthorized != nil && *status.AutomationAuthorized:
		automation.Level, automation.Detail = "ok", "AppleScript 查询已成功。"
	case status.AutomationAuthorized != nil:
		automation.Level, automation.Detail, automation.Hint = "error", "macOS 拒绝了 Apple Events。", status.AutomationError
	case status.AutomationError != "":
		automation.Level, automation.Detail = "warn", status.AutomationError
	case probe.processErr != nil:
		automation.Detail = "进程状态未知，未发送 AppleScript。"
	}
	session := AmphetamineCheckItem{ID: "session", Label: "会话与合盖模式", Level: "info", Detail: "没有活动会话。"}
	switch {
	case status.AutomationError != "" || probe.processErr != nil:
		session.Detail = "无法确认会话与合盖模式状态。"
	case status.SessionActive:
		session.Level, session.Detail = "ok", "会话正在运行。"
	}
	if status.Installed && status.AutomationError == "" && probe.processErr == nil {
		if !status.Running {
			session.Detail += "磁盘默认偏好显示"
		}
		if status.ClosedDisplayEnabled {
			session.Detail += "合盖不休眠已开启。"
		} else {
			session.Detail += "合盖不休眠未开启。"
		}
	}
	if status.SessionIsTrigger || status.SessionRemainingSec == -1 {
		session.Hint = amphetamineTriggerWarning
	}
	pmset := AmphetamineCheckItem{ID: "pmset", Label: "系统电源断言", Level: "info", Detail: "pmset 未提供 SleepDisabled。"}
	if probe.sleepErr != nil {
		pmset.Level, pmset.Detail = "warn", "无法读取 pmset 的 SleepDisabled。"
	} else if status.SystemSleepDisabled != nil {
		pmset.Level = "ok"
		pmset.Detail = "SleepDisabled = " + strconv.FormatBool(*status.SystemSleepDisabled) + "。"
	}
	if probe.assertionsErr == nil {
		pmset.Detail += fmt.Sprintf("检测到 %d 条 Amphetamine 断言。", len(status.ActiveAssertions))
	} else {
		pmset.Level = "warn"
		pmset.Detail += "无法读取 pmset 活跃断言。"
	}
	powerProtect := AmphetamineCheckItem{ID: "power_protect", Label: "Power Protect", Level: "ok", Detail: probe.helperDetail, Hint: amphetaminePowerHint}
	if probe.helperWarning {
		powerProtect.Level = "warn"
	}
	return AmphetamineDebugReport{
		Status: status, Checks: []AmphetamineCheckItem{install, process, automation, session, pmset, powerProtect},
		RawAssertions: probe.rawAssertions, CheckedAt: status.CheckedAt,
	}
}

type amphetamineStoppedPolicy int

const (
	amphetamineRequireSession amphetamineStoppedPolicy = iota
	amphetamineNoOpWhenStopped
	amphetamineLaunchWhenStopped
)

func (env amphetamineEnv) start(opts AmphetamineStartOptions) (AmphetamineStatus, error) {
	if opts.DurationMinutes < 0 || opts.DurationMinutes > 1440 {
		return AmphetamineStatus{}, errors.New("Amphetamine 会话时长必须为 0 至 1440 分钟。")
	}
	interval := "minutes"
	if opts.DurationMinutes == 0 {
		interval = "0"
	}
	// The app may already have started a session at launch or via a Trigger.
	closedDisplay := amphetamineClosedDisplayCommand(opts.ClosedDisplayMode)
	commands := fmt.Sprintf(`if (session is active) then
    %s
else
    start new session with options {duration:%d, interval:%s, displaySleepAllowed:%t}
    %s
end if`, closedDisplay, opts.DurationMinutes, interval, opts.AllowDisplaySleep, closedDisplay)
	return env.control(commands, amphetamineLaunchWhenStopped)
}

func amphetamineClosedDisplayCommand(enabled bool) string {
	if enabled {
		return "enable closed display mode"
	}
	return "disable closed display mode"
}

func (env amphetamineEnv) stop() (AmphetamineStatus, error) {
	return env.control("end session", amphetamineNoOpWhenStopped)
}

func (env amphetamineEnv) setClosedDisplay(enabled bool) (AmphetamineStatus, error) {
	return env.control(amphetamineClosedDisplayCommand(enabled), amphetamineRequireSession)
}

func (env amphetamineEnv) setDisplaySleep(allowed bool) (AmphetamineStatus, error) {
	command := "prevent display sleep"
	if allowed {
		command = "allow display sleep"
	}
	return env.control(command, amphetamineRequireSession)
}

func (env amphetamineEnv) control(commands string, policy amphetamineStoppedPolicy) (AmphetamineStatus, error) {
	amphetamineControlMu.Lock()
	defer amphetamineControlMu.Unlock()

	status := env.baseStatus()
	if !status.Installed {
		return env.controlResult(status, errors.New(amphetamineNotInstalled))
	}
	running, err := env.running(context.Background(), status.AppPath)
	if err != nil {
		return AmphetamineStatus{}, err
	}
	if !running && policy == amphetamineLaunchWhenStopped {
		if err := env.launch(status.AppPath); err != nil {
			return env.controlFailure(status, err)
		}
		running = true
	}
	status.Running = running
	if running {
		if policy == amphetamineRequireSession {
			// Both setters change global preferences when there is no session.
			commands = amphetamineSessionGuard + commands
		}
		err := env.script(&status, commands+"\n")
		if errors.Is(err, errAmphetamineNoSession) {
			latest, inspectErr := env.inspect().result()
			if inspectErr != nil {
				return AmphetamineStatus{}, errors.Join(err, inspectErr)
			}
			return latest, err
		}
		if err != nil {
			status.AutomationError = err.Error()
			return env.controlFailure(status, err)
		}
	}
	if !status.Running && policy != amphetamineNoOpWhenStopped {
		return env.controlResult(status, errors.New(amphetamineNotRunning))
	}
	return env.controlResult(status, nil)
}

func (env amphetamineEnv) controlFailure(status AmphetamineStatus, err error) (AmphetamineStatus, error) {
	running, probeErr := env.running(context.Background(), status.AppPath)
	if probeErr == nil {
		status.Running = running
	}
	// Only a confirmed exit or permission denial justifies a change event.
	// An unknown command outcome must leave CheckedAt zero for the UI retry.
	if status.AutomationAuthorized == nil && (probeErr != nil || running) {
		return AmphetamineStatus{}, err
	}
	return env.controlResult(status, err)
}

func (env amphetamineEnv) controlResult(status AmphetamineStatus, err error) (AmphetamineStatus, error) {
	if err != nil {
		status.Warnings = append(status.Warnings, err.Error())
	}
	if status.Installed && !status.Running {
		env.defaults(&status)
	}
	probe := amphetamineProbe{status: status}
	env.inspectSystem(&probe)
	return probe.status, err
}

func (env amphetamineEnv) launch(appPath string) error {
	if out, err := env.command(context.Background(), "/usr/bin/open", "-g", "-b", AmphetamineBundleID); err != nil {
		return fmt.Errorf("无法启动 Amphetamine：%w（%s）", err, strings.TrimSpace(out))
	}
	ctx, cancel := context.WithTimeout(context.Background(), amphetamineLaunchTimeout)
	defer cancel()
	deadline := env.now().Add(amphetamineLaunchTimeout)
	for ctx.Err() == nil && env.now().Before(deadline) {
		if running, _ := env.running(ctx, appPath); running {
			return nil
		}
		if remaining := deadline.Sub(env.now()); remaining > 0 && ctx.Err() == nil {
			env.sleep(min(amphetaminePollInterval, remaining))
		}
	}
	return errors.New("等待 Amphetamine 进程启动超时，请确认应用可正常打开后重试。")
}

func (env amphetamineEnv) open(action string) error {
	var args []string
	switch action {
	case "app":
		if env.appPath() == "" {
			return errors.New(amphetamineNotInstalled)
		}
		args = []string{"-b", AmphetamineBundleID}
	case "store":
		args = []string{"https://apps.apple.com/app/amphetamine/id937984704"}
	case "automation_settings":
		args = []string{"x-apple.systempreferences:com.apple.preference.security?Privacy_Automation"}
	case "power_protect_docs":
		args = []string{"https://github.com/x74353/Amphetamine-Power-Protect"}
	default:
		return errors.New("非法的 Amphetamine 快捷操作。")
	}
	if out, err := env.command(context.Background(), "/usr/bin/open", args...); err != nil {
		return fmt.Errorf("无法打开 Amphetamine 快捷操作：%w（%s）", err, strings.TrimSpace(out))
	}
	return nil
}
