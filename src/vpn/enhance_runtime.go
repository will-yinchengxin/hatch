package vpn

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ─── Validation with the real core ───────────────────────────────────────────

func coreBinary() string {
	home, _ := os.UserHomeDir()
	for _, p := range []string{
		"/Applications/Clash Verge.app/Contents/MacOS/verge-mihomo",
		filepath.Join(home, "Applications/Clash Verge.app/Contents/MacOS/verge-mihomo"),
	} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

var coreErrRe = regexp.MustCompile(`level=(?:error|fatal) msg="([^"]+)"`)

// testConfig runs `verge-mihomo -t` on a full config, using the Clash Verge
// data dir for geodata. It is skipped when the core binary is not installed.
func (m Manager) testConfig(content []byte) error {
	if m.skipCoreCheck {
		return nil
	}
	bin := coreBinary()
	dir, err := m.DataDir()
	if bin == "" || err != nil {
		return nil
	}
	tmp, err := os.MkdirTemp("", "hatch-vpn-check")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "config.yaml")
	if err := os.WriteFile(file, content, 0o600); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-t", "-d", dir, "-f", file).CombinedOutput()
	if err == nil {
		return nil
	}
	var msgs []string
	for _, mm := range coreErrRe.FindAllStringSubmatch(string(out), 3) {
		msgs = append(msgs, mm[1])
	}
	if len(msgs) == 0 {
		msgs = append(msgs, strings.TrimSpace(lastLine(string(out))))
	}
	return fmt.Errorf("Clash 内核校验未通过：%s", strings.Join(msgs, "；"))
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

// ─── Script runner (JavaScriptCore via osascript) ────────────────────────────

const scriptRunner = `ObjC.import('Foundation');
function readFile(p) { return $.NSString.stringWithContentsOfFileEncodingError(p, $.NSUTF8StringEncoding, null).js; }
function run(argv) {
  var config = JSON.parse(readFile(argv[0]));
  var src = readFile(argv[1]);
  var console = { log: function () {}, warn: function () {}, error: function () {}, info: function () {} };
  var main = new Function('console', src + '\n;return typeof main === "function" ? main : null;')(console);
  if (!main) throw new Error('脚本中没有找到 main 函数');
  var out = main(config, argv[2] || '');
  if (out === null || typeof out !== 'object' || Array.isArray(out)) throw new Error('main 必须返回配置对象 config');
  return JSON.stringify(out);
}`

var osaErrRe = regexp.MustCompile(`execution error: (?:Error: )?(.*?) \(-\d+\)`)

// runScript executes a Clash Verge script's main(config) on cfg the same way
// Verge does, so a broken or no-op script is caught before it is saved.
func runScript(code string, cfg map[string]any) (map[string]any, error) {
	tmp, err := os.MkdirTemp("", "hatch-vpn-script")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{"runner.js": []byte(scriptRunner), "config.json": cfgJSON, "script.js": []byte(code)}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(tmp, name), data, 0o600); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", filepath.Join(tmp, "runner.js"),
		filepath.Join(tmp, "config.json"), filepath.Join(tmp, "script.js"), "hatch")
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if mm := osaErrRe.FindStringSubmatch(msg); mm != nil {
			msg = mm[1]
		}
		return nil, fmt.Errorf("脚本运行出错：%s", msg)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &out); err != nil {
		return nil, fmt.Errorf("脚本返回的不是有效配置: %w", err)
	}
	return normalizeNumbers(out).(map[string]any), nil
}
