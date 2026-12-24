package hostmonitor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hatch/core/macos"
)

const (
	pmsetPath  = "/usr/bin/pmset"
	sudoPath   = "/usr/bin/sudo"
	visudoPath = "/usr/sbin/visudo"
	sudoersDir = "/private/etc/sudoers.d"
	helperPath = sudoersDir + "/hatch_disablesleep"
)

type wakeEnv struct {
	helper            *sampleCache[bool]
	command           func(context.Context, string, ...string) (string, error)
	currentUser       func() (string, error)
	acquireAssertions func(int, bool) (func(), error)
	now               func() time.Time
	newTicker         func(time.Duration) (<-chan time.Time, func())
	notify            func(string, string)
	promptContext     context.Context
	shutdownWait      time.Duration
	notifyExit        func(string, string)
}

func localWakeEnv() wakeEnv {
	return wakeEnv{
		command: func(ctx context.Context, path string, args ...string) (string, error) {
			// nil Stdin connects the command to the null device.
			out, err := exec.CommandContext(ctx, path, args...).CombinedOutput()
			return string(out), err
		},
		currentUser: func() (string, error) {
			u, err := user.Current()
			if err != nil {
				return "", err
			}
			return u.Username, nil
		},
		acquireAssertions: acquireSleepAssertions,
		now:               time.Now,
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
		notify: macos.Notify,
		// NotifyChecked waits for submission and has its own five-second timeout.
		notifyExit:    func(title, body string) { _ = macos.NotifyChecked(title, body) },
		promptContext: context.Background(),
	}
}

func (e wakeEnv) run(ctx context.Context, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return e.command(ctx, path, args...)
}

const (
	wakeOff = "/usr/bin/pmset -a disablesleep 0"
	wakeOn  = "/usr/bin/pmset -a disablesleep 1"
)

// Only exact positive entries with a known root run-as can grant access.
// A later matching rule wins, even if it is less specific. Unknown syntax
// can revoke a grant but must never create one.
func (e wakeEnv) helperInstalled() bool {
	out, err := e.run(context.Background(), sudoPath, "-n", "-l")
	if err != nil {
		return false
	}
	var off, on bool
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		root := true
		if strings.HasPrefix(line, "(") {
			runAs, rest, ok := strings.Cut(line, ")")
			if !ok {
				off, on = false, false
				continue
			}
			switch runAs {
			case "(root", "(ALL", "(ALL : ALL", "(root : wheel":
			default:
				root = false
			}
			line = strings.TrimSpace(rest)
		}
		// The default is PASSWD on each new list. Within a list, tags
		// carry forward to subsequent commands until explicitly changed.
		free := false
		for _, item := range strings.Split(line, ",") {
			item = strings.TrimSpace(item)
			if rest, ok := strings.CutPrefix(item, "NOPASSWD:"); ok {
				free, item = true, strings.TrimSpace(rest)
			} else if rest, ok := strings.CutPrefix(item, "PASSWD:"); ok {
				free, item = false, strings.TrimSpace(rest)
			}
			negated := strings.HasPrefix(item, "!")
			cmd := strings.TrimSpace(strings.TrimPrefix(item, "!"))
			switch cmd {
			case wakeOff:
				off = root && free && !negated
			case wakeOn:
				on = root && free && !negated
			default:
				// ALL, bare pmset, directories, globs, aliases, and unknown
				// tags may cover either command. Only ignore provably unrelated
				// literal paths. Do not inherit a grant through unknown tags.
				if !unrelatedWakeCommand(cmd) {
					off, on = false, false
					if strings.Contains(cmd, ":") {
						free = false
					}
				}
			}
		}
	}
	return off && on
}

func unrelatedWakeCommand(command string) bool {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	path := fields[0]
	return strings.HasPrefix(path, "/") && !strings.ContainsAny(path, `*?[]\^`) &&
		!strings.HasSuffix(path, "/") && filepath.Clean(path) != pmsetPath
}

func (e wakeEnv) admin(shell string) error {
	if e.promptContext.Err() != nil {
		return errWakeClosed
	}
	ctx, cancel := context.WithTimeout(e.promptContext, 2*time.Minute)
	defer cancel()
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(shell)
	out, err := e.command(ctx, "/usr/bin/osascript", "-e", `do shell script "`+escaped+`" with administrator privileges`)
	if err == nil {
		return nil
	}
	if strings.Contains(out, "-128") || strings.Contains(out, "取消") || strings.Contains(strings.ToLower(out), "cancel") {
		return errors.New("已取消管理员授权")
	}
	if ctx.Err() != nil {
		return fmt.Errorf("管理员授权已中断：%w", ctx.Err())
	}
	return fmt.Errorf("管理员操作失败：%w %s", err, strings.TrimSpace(out))
}

func (e wakeEnv) setSystemSleepDisabled(disabled, allowPrompt bool) error {
	defer e.helper.invalidate()
	value := "0"
	if disabled {
		value = "1"
	}
	_, err := e.run(context.Background(), sudoPath, "-n", pmsetPath, "-a", "disablesleep", value)
	if err == nil {
		return nil
	}
	if !allowPrompt {
		return fmt.Errorf("无法免密恢复系统休眠，请手动恢复：%w", err)
	}
	return e.admin(pmsetPath + " -a disablesleep " + value)
}

var wakeUser = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
var sudoAlias = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

func wakeQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func (e wakeEnv) installHelper() error {
	defer e.helper.invalidate()
	name, err := e.currentUser()
	if err != nil {
		return fmt.Errorf("无法获取当前用户名：%w", err)
	}
	// ALL and User_Alias identifiers must never expand the grantee set.
	if !wakeUser.MatchString(name) || sudoAlias.MatchString(name) {
		return errors.New("用户名不适用于免密规则")
	}
	const header = "# Managed by Hatch — passwordless lid-closed sleep toggle"
	line := name + " ALL=(root) NOPASSWD: /usr/bin/pmset -a disablesleep 0, /usr/bin/pmset -a disablesleep 1"
	dir, err := os.MkdirTemp("/private/tmp", "hatch-wake-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "rule")
	if err := os.WriteFile(file, []byte(header+"\n"+line+"\n"), 0600); err != nil {
		return err
	}
	if out, err := e.run(context.Background(), visudoPath, "-cf", file); err != nil {
		return fmt.Errorf("免密规则预校验失败：%w %s", err, strings.TrimSpace(out))
	}
	// Only Go reads the preflight file. The elevated transaction creates
	// its own bytes and waits for the actual caller's sudo policy check.
	ready := dir + ".ready"
	script := strings.Join([]string{
		"set -eu",
		"umask 077",
		"target=" + helperPath,
		"ready=" + wakeQuote(ready),
		"reply=" + wakeQuote(dir),
		`[ ! -L ` + sudoersDir + ` ] || exit 1`,
		"if [ ! -d " + sudoersDir + " ]; then /usr/bin/install -d -m 0750 -o root -g wheel " + sudoersDir + "; fi",
		managedRuleCheck,
		"stage=$(/usr/bin/mktemp -d " + sudoersDir + "/.hatch.XXXXXXXX)",
		`pending=0
signaled=0
cleanup() {
  if [ "$pending" = 1 ] && [ ! -e "$stage/rule" ]; then
    if [ -L "$target" ] || [ "$(/usr/bin/stat -f %i "$target")" != "$installed" ]; then
      echo "规则在复核期间被外部替换，保留暂存目录 $stage" >&2
      exit 1
    fi
    if [ -f "$stage/old" ]; then
      /bin/mv -f "$stage/old" "$target" || { echo "无法回滚，备份位于 $stage" >&2; exit 1; }
    else
      /bin/rm -f "$target" || exit 1
    fi
  fi
  if [ "$signaled" = 1 ]; then /bin/rmdir "$ready"; fi
  /bin/rm -f "$stage/rule" "$stage/old"
  /bin/rmdir "$stage"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
/bin/chmod -N "$stage"
/bin/chmod 0700 "$stage"
umask 0377`,
		`/usr/bin/printf '%s\n' ` + wakeQuote(header) + " " + wakeQuote(line) + ` > "$stage/rule"`,
		`/bin/chmod -N "$stage/rule"
/usr/bin/xattr -c "$stage/rule"
/usr/sbin/chown root:wheel "$stage/rule"
/bin/chmod 0440 "$stage/rule"
[ -f "$stage/rule" ] && [ ! -L "$stage/rule" ] && [ "$(/usr/bin/stat -f %l "$stage/rule")" = 1 ] || exit 1
/usr/sbin/visudo -cf "$stage/rule"
installed=$(/usr/bin/stat -f %i "$stage/rule")
if [ -f "$target" ]; then /bin/ln "$target" "$stage/old"; fi
pending=1
/bin/mv -f "$stage/rule" "$target"
umask 077
/bin/mkdir "$ready"
signaled=1
i=0
while [ "$i" -lt 100 ]; do
  if [ -d "$reply/commit" ]; then pending=0; exit 0; fi
  if [ -d "$reply/abort" ]; then break; fi
  /bin/sleep 0.1
  i=$((i+1))
done
echo '免密规则复核失败或超时，正在回滚' >&2
exit 1`,
	}, "\n")
	done := make(chan error, 1)
	go func() { done <- e.admin(script) }()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if err == nil {
				return errors.New("免密规则安装未完成复核")
			}
			return err
		case <-tick.C:
			if info, err := os.Lstat(ready); err != nil || !info.IsDir() {
				continue
			}
			reply := "abort"
			if e.helperInstalled() {
				reply = "commit"
			}
			err := os.Mkdir(filepath.Join(dir, reply), 0700)
			adminErr := <-done
			if reply != "commit" || err != nil {
				return errors.Join(errors.New("免密规则复核失败，已请求回滚"), err, adminErr)
			}
			return adminErr
		}
	}
}

const managedRuleCheck = `if [ -e "$target" ] || [ -L "$target" ]; then
  if [ -L "$target" ] || [ ! -f "$target" ] || [ "$(/usr/bin/stat -f %l "$target")" != 1 ]; then
    echo '拒绝操作非普通文件或链接' >&2; exit 1
  fi
  case "$(/usr/bin/head -n 1 "$target")" in
    '# Managed by Hatch'|'# Managed by Hatch '*) ;;
    *) echo '拒绝操作非 Hatch 托管的免密规则' >&2; exit 1 ;;
  esac
fi`

func (e wakeEnv) uninstallHelper() error {
	defer e.helper.invalidate()
	return e.admin(strings.Join([]string{
		"set -eu", wakeOff,
		`power=$(/usr/bin/pmset -g)`,
		`/usr/bin/printf '%s\n' "$power" | /usr/bin/awk '$1 == "SleepDisabled" && $2 == "0" { ok=1 } END { exit !ok }'`,
		"target=" + helperPath,
		"[ ! -L " + sudoersDir + " ] || exit 1",
		managedRuleCheck,
		`/bin/rm -f "$target"`,
	}, "\n"))
}

var sleepFlag = regexp.MustCompile(`(?m)^[ \t]*SleepDisabled[ \t]+([01])[ \t]*$`)
var lidFlag = regexp.MustCompile(`"AppleClamshellState"\s*=\s*(Yes|No)\b`)
var batteryLevel = regexp.MustCompile(`(?:^|\s)([0-9]{1,3})%;`)

func readWakeFlag(pattern *regexp.Regexp, raw string, err error) *bool {
	match := pattern.FindStringSubmatch(raw)
	if err != nil || match == nil {
		return nil
	}
	v := match[1] == "1" || match[1] == "Yes"
	return &v
}

func (e wakeEnv) power(ctx context.Context) (ac *bool, percent *int) {
	raw, err := e.run(ctx, pmsetPath, "-g", "batt")
	if err != nil {
		return nil, nil
	}
	if source := powerSourcePattern.FindStringSubmatch(raw); source != nil {
		switch source[1] {
		case "AC Power", "Battery Power":
			onAC := source[1] == "AC Power"
			ac = &onAC
		}
	}
	for _, line := range strings.Split(raw, "\n") {
		if !strings.Contains(line, "InternalBattery") || strings.Contains(line, "present: false") {
			continue
		}
		if match := batteryLevel.FindStringSubmatch(line); match != nil {
			n, _ := strconv.Atoi(match[1])
			if n <= 100 {
				percent = &n
			}
		}
		break
	}
	return ac, percent
}

func (e wakeEnv) sleepDisabled() *bool {
	raw, err := e.run(context.Background(), pmsetPath, "-g")
	return readWakeFlag(sleepFlag, raw, err)
}

func (e wakeEnv) inspect(s *CaffeinateStatus) {
	ctx := context.Background()
	raw, err := e.run(ctx, "/usr/sbin/ioreg", "-r", "-k", "AppleClamshellState", "-d", "1")
	s.LidClosed = readWakeFlag(lidFlag, raw, err)
	s.OnACPower, s.BatteryPercent = e.power(ctx)
	if e.helper == nil {
		s.HelperInstalled = e.helperInstalled()
	} else {
		s.HelperInstalled = e.helper.get(30*time.Second, e.helperInstalled)
	}
	s.CheckedAt = e.now().UnixMilli()
}

func wakeWarnings(s *CaffeinateStatus, restoreWarning string) {
	switch {
	case s.SystemSleepDisabled == nil && s.ResidualSleepDisabled:
		s.Warnings = append(s.Warnings, "上次检测到的休眠残留尚未确认清除，请手动恢复系统休眠。")
	case s.SystemSleepDisabled == nil:
		s.Warnings = append(s.Warnings, "无法确认系统 SleepDisabled 状态。")
	case s.ResidualSleepDisabled:
		s.Warnings = append(s.Warnings, "系统仍禁止休眠（SleepDisabled=1），请恢复系统休眠。")
	case s.PreventLidSleep && !*s.SystemSleepDisabled:
		s.Warnings = append(s.Warnings, "系统已允许休眠，合盖设置未生效。")
	}
	if restoreWarning != "" && (s.SystemSleepDisabled == nil || s.ResidualSleepDisabled) {
		s.Warnings = append(s.Warnings, restoreWarning)
	}
	if s.PreventLidSleep && !s.HelperInstalled {
		s.Warnings = append(s.Warnings, "未检测到免密授权，到期、低电量或退出时可能需要手动恢复休眠。")
	}
}

type WakeCheckItem struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Level  string `json:"level"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

type WakeDebugReport struct {
	Status        CaffeinateStatus `json:"status"`
	Checks        []WakeCheckItem  `json:"checks"`
	RawAssertions string           `json:"rawAssertions,omitempty"`
	CheckedAt     int64            `json:"checkedAt"`
}

func (e wakeEnv) diagnose(s CaffeinateStatus) WakeDebugReport {
	session := WakeCheckItem{ID: "session", Label: "防休眠会话", Level: "info", Detail: "当前没有运行中的会话。"}
	if s.Active {
		session.Level, session.Detail = "ok", "已阻止空闲休眠，允许屏幕熄灭。"
		if s.PreventDisplay {
			session.Detail = "已阻止空闲休眠并保持亮屏。"
		}
		if s.ExpiresAt != 0 && s.ExpiresAt <= s.CheckedAt {
			session.Level, session.Detail = "warn", "会话已到期，等待清理。"
		}
	}
	lid := WakeCheckItem{ID: "lid_sleep", Label: "合盖与系统休眠", Level: "ok", Detail: "SleepDisabled=0，允许系统休眠。"}
	switch {
	case s.SystemSleepDisabled == nil && s.ResidualSleepDisabled:
		lid.Level, lid.Detail, lid.Hint = "warn", "休眠恢复尚未确认，当前无法读取 SleepDisabled。", "请手动恢复系统休眠。"
	case s.SystemSleepDisabled == nil:
		lid.Level, lid.Detail = "warn", "无法读取 SleepDisabled。"
	case s.ResidualSleepDisabled:
		lid.Level, lid.Detail, lid.Hint = "warn", "会话外仍有 SleepDisabled=1。", "请恢复系统休眠。"
	case s.PreventLidSleep && !*s.SystemSleepDisabled:
		lid.Level, lid.Detail = "error", "合盖防休眠未生效（SleepDisabled=0）。"
	case s.PreventLidSleep:
		lid.Detail = "SleepDisabled=1，已阻止合盖休眠。"
	}
	if s.LidClosed != nil {
		if *s.LidClosed {
			lid.Detail += "机盖已合上。"
		} else {
			lid.Detail += "机盖已打开。"
		}
	}
	helper := WakeCheckItem{ID: "helper", Label: "免密授权", Level: "ok", Detail: "两条 pmset 命令均通过权限检查。"}
	if !s.HelperInstalled {
		helper.Level, helper.Detail = "info", "使用按需管理员授权。"
		if s.PreventLidSleep {
			helper.Level, helper.Hint = "warn", "自动恢复可能失败，建议安装免密规则。"
		}
	}
	power := WakeCheckItem{ID: "power", Label: "电源与电量", Level: "info", Detail: "电源来源未知。"}
	if s.OnACPower != nil {
		power.Level, power.Detail = "ok", "电池供电。"
		if *s.OnACPower {
			power.Detail = "外接电源供电。"
		}
	}
	if s.BatteryPercent != nil {
		power.Detail += fmt.Sprintf("剩余 %d%%。", *s.BatteryPercent)
		if s.OnACPower != nil && !*s.OnACPower && *s.BatteryPercent <= s.LowBatteryPercent {
			power.Level, power.Hint = "warn", "电量已达保护阈值，请接入电源。"
		}
	} else {
		power.Detail += "未读取到电池电量。"
	}
	raw, err := e.run(context.Background(), pmsetPath, "-g", "assertions")
	assertions := WakeCheckItem{ID: "assertions", Label: "Hatch 电源断言", Level: "ok"}
	if err != nil {
		raw = ""
		assertions.Level, assertions.Detail = "warn", "无法读取系统电源断言。"
	} else {
		owner := fmt.Sprintf("pid %d(", os.Getpid())
		var owned []string
		for _, line := range strings.Split(raw, "\n") {
			if strings.Contains(line, owner) && strings.Contains(line, "Hatch Keep Awake") {
				owned = append(owned, strings.TrimSpace(line))
			}
		}
		summary := strings.Join(owned, "\n")
		assertions.Detail = strings.TrimSpace(fmt.Sprintf("检测到 %d 条 Hatch 断言。\n%s", len(owned), summary))
		if strings.Contains(summary, "PreventUserIdleSystemSleep") != s.Active ||
			strings.Contains(summary, "PreventUserIdleDisplaySleep") != s.PreventDisplay {
			assertions.Level, assertions.Hint = "warn", "断言与当前会话不一致，请重新启动会话。"
		}
	}
	return WakeDebugReport{Status: s, Checks: []WakeCheckItem{session, lid, helper, power, assertions}, RawAssertions: raw, CheckedAt: s.CheckedAt}
}
