package vpn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var errCommitConflict = errors.New("保存期间检测到外部配置冲突")
var errMissingRuntime = errors.New("运行配置文件 clash-verge.yaml 缺失或为空，请先在 Clash Verge Rev 中启动或重载当前订阅后再试")

func runtimePayload(doc *yaml.Node, socket string) ([]byte, error) {
	if ctl := mapGet(doc.Content[0], "external-controller-unix"); ctl != nil {
		orig := ctl.Value
		defer func() { ctl.Value = orig }()
		ctl.Value = socket
	}
	return encodeYAMLDoc(doc)
}

// A zero port is disabled. Missing or disabled listeners must not replace
// active ones. Nonzero ports must be in the TCP/UDP port range.
func runtimePort(v any) (int, error) {
	if v == nil {
		return 0, nil
	}
	port, err := strconv.Atoi(fmt.Sprint(v))
	if err != nil || port < 0 || port > 65535 {
		return 0, errors.New("代理端口必须为 1..65535，或用 0 禁用")
	}
	return port, nil
}

func validateMembers(config map[string]any, key string) (int, error) {
	if config[key] == nil {
		return 0, nil
	}
	members, ok := config[key].([]any)
	if !ok {
		return 0, fmt.Errorf("%s 必须是列表", key)
	}
	for _, member := range members {
		if strings.TrimSpace(nameOf(member)) == "" {
			return 0, fmt.Errorf("%s 含有空条目或缺少名称", key)
		}
	}
	return len(members), nil
}

// Always inspect the decoded baseline before considering changes introduced
// by the editor. YAML merge keys can leave a syntactically non-empty map empty.
func (ep *coreEndpoint) guardRuntime(before, after map[string]any) (string, error) {
	if len(before) == 0 {
		return "", errMissingRuntime
	}
	cfg, err := ep.liveConfig()
	if err != nil {
		return "", fmt.Errorf("读取内核当前模式和端口失败，已中止热重载: %w", err)
	}
	substantive := len(seqOf(before["rules"])) > 0
	if providers, ok := before["proxy-providers"].(map[string]any); ok && len(providers) > 0 {
		substantive = true
	}
	for _, listener := range []struct {
		key  string
		live int
	}{{"mixed-port", cfg.Mixed}, {"port", cfg.HTTP}, {"socks-port", cfg.SOCKS}} {
		key := listener.key
		old, err := runtimePort(before[key])
		if err != nil {
			return "", fmt.Errorf("clash-verge.yaml 的 %s 无效: %w", key, err)
		}
		if listener.live < 0 || listener.live > 65535 {
			return "", fmt.Errorf("内核返回的 %s 端口无效", key)
		}
		if listener.live > 0 && old != listener.live {
			return "", fmt.Errorf("clash-verge.yaml 缺少正在使用的 %s 端口或与内核不一致，请在 Clash Verge Rev 中重载当前订阅", key)
		}
		next, err := runtimePort(after[key])
		if err != nil {
			return "", fmt.Errorf("候选配置的 %s 无效: %w", key, err)
		}
		if old > 0 && next == 0 {
			return "", fmt.Errorf("拒绝热重载：不能清空运行配置中的代理端口 %s", key)
		}
		substantive = substantive || old > 0
	}
	for _, key := range []string{"proxies", "proxy-groups"} {
		old, err := validateMembers(before, key)
		if err != nil {
			return "", fmt.Errorf("clash-verge.yaml 无效: %w", err)
		}
		next, err := validateMembers(after, key)
		if err != nil {
			return "", fmt.Errorf("候选运行配置无效: %w", err)
		}
		if old > 0 && next == 0 {
			return "", fmt.Errorf("拒绝热重载：不能清空运行配置中的 %s", key)
		}
		substantive = substantive || old > 0
	}
	if !substantive {
		return "", errors.New("clash-verge.yaml 缺少有效的代理端口、节点、策略组或规则，请在 Clash Verge Rev 中重载当前订阅")
	}
	return cfg.Mode, nil
}

type runtimeConfig struct {
	ProxyPorts
	Mode string `json:"mode"`
}

// Read mode and ports together from the same endpoint that will receive PUT.
func (ep *coreEndpoint) liveConfig() (runtimeConfig, error) {
	var cfg runtimeConfig
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := ep.doRequest(ctx, http.MethodGet, "/configs", nil)
	if err != nil {
		return cfg, err
	}
	data, err := ep.readResponse(resp)
	if err != nil || len(data) == 0 {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	cfg.Mode = strings.ToLower(cfg.Mode)
	switch cfg.Mode {
	case "rule", "global", "direct", "":
		return cfg, nil
	default:
		return cfg, fmt.Errorf("未知代理模式 %q", cfg.Mode)
	}
}

// applyRuntime is the standalone reload path without persistent edits.
func (m Manager) applyRuntime(doc *yaml.Node) (bool, []byte, error) {
	ep, err := m.runtimeEndpoint()
	if err != nil {
		return false, nil, err
	}
	dir, err := m.DataDir()
	if err != nil {
		return false, nil, err
	}
	base, _, _, err := readRuntime(filepath.Join(dir, "clash-verge.yaml"))
	if err != nil {
		return false, nil, err
	}
	update, err := m.applyRuntimeAt(base, doc, ep, nil)
	return update.disk != nil, update.disk, err
}

// disk is nil for offline validation. previous is pinned to the live socket.
type runtimeUpdate struct {
	disk, previous []byte
	modeMissing    bool
}

func (m Manager) applyRuntimeAt(base, candidate *yaml.Node, ep *coreEndpoint, check func() error) (runtimeUpdate, error) {
	if ep == nil {
		data, err := encodeYAMLDoc(candidate)
		if err == nil {
			err = m.testConfig(data)
		}
		return runtimeUpdate{}, err
	}
	var before, after map[string]any
	if err := base.Decode(&before); err != nil {
		return runtimeUpdate{}, fmt.Errorf("clash-verge.yaml 无效: %w", err)
	}
	if err := candidate.Decode(&after); err != nil {
		return runtimeUpdate{}, fmt.Errorf("候选运行配置无效: %w", err)
	}
	mode, err := ep.guardRuntime(before, after)
	if err != nil {
		return runtimeUpdate{}, err
	}
	if mode != "" {
		// Respect explicit mode edits in enhancement files. Rule edits never set it.
		old, next := mapGet(base.Content[0], "mode"), mapGet(candidate.Content[0], "mode")
		if next == nil || old != nil && strings.EqualFold(next.Value, old.Value) {
			mapSet(candidate.Content[0], "mode", strNode(mode, ""))
		}
		mapSet(base.Content[0], "mode", strNode(mode, ""))
	}
	previous, err := runtimePayload(base, ep.key.socket)
	if err != nil {
		return runtimeUpdate{}, err
	}
	disk, err := encodeYAMLDoc(candidate)
	if err != nil {
		return runtimeUpdate{}, err
	}
	payload, err := runtimePayload(candidate, ep.key.socket)
	if err != nil {
		return runtimeUpdate{}, err
	}
	if check != nil {
		if err := check(); err != nil {
			return runtimeUpdate{}, err
		}
	}
	if err := ep.reloadCore(payload); err != nil {
		if errors.Is(err, errCoreUnreachable) {
			return runtimeUpdate{}, m.testConfig(disk)
		}
		return runtimeUpdate{}, err
	}
	return runtimeUpdate{disk: disk, previous: previous, modeMissing: mode == ""}, nil
}

// commitRuntime rechecks source identity across slow validation and the PUT.
// A failed disk transaction is compensated on the same authenticated socket.
func (m Manager) commitRuntime(res *RulesSaveResult, path string, raw []byte, candidate *yaml.Node, writes []ruleWrite, checkSources func() error) error {
	check := func() error {
		if err := checkSources(); err != nil {
			return err
		}
		data, err := readOptional(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(raw, data) || (raw == nil) != (data == nil) {
			return errors.New("运行配置文件 clash-verge.yaml 已在外部被修改，请重新读取后再保存")
		}
		return nil
	}
	base, err := parseYAMLDoc(path, raw)
	if err != nil {
		return err
	}
	ep, err := m.runtimeEndpoint()
	if err != nil {
		return err
	}
	update, err := m.applyRuntimeAt(base, candidate, ep, check)
	if err != nil {
		return err
	}
	res.Applied = update.disk != nil
	if res.Applied {
		if update.modeMissing {
			res.Warnings = append(res.Warnings, "内核未返回当前模式，已沿用运行配置中的模式，请确认切换状态。")
		}
		writes = append(writes, ruleWrite{path: path, data: update.disk})
	}
	if err = check(); err != nil {
		err = fmt.Errorf("%w: %w", errCommitConflict, err)
	} else {
		err = commitRulesChecked(writes, check)
	}
	if err == nil || !res.Applied {
		return err
	}

	// A failed backup or replacement may itself be caused by an outside
	// change. Only compensate while the original sources still match.
	if !errors.Is(err, errCommitConflict) {
		if drift := check(); drift != nil {
			err = errors.Join(err, fmt.Errorf("%w: %w", errCommitConflict, drift))
		}
	}
	if errors.Is(err, errCommitConflict) {
		res.Applied = false
		return fmt.Errorf("%w；未覆盖当前内核，请在 Clash Verge Rev 中手动重载当前订阅后重新读取", err)
	}
	if undo := ep.reloadCore(update.previous); undo != nil {
		return errors.Join(err, fmt.Errorf("内核回滚失败: %w", undo))
	}
	res.Applied = false
	return err
}
