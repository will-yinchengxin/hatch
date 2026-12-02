package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"hatch/ai/agent"
	"hatch/core/fsutil"
)

func antigravityFile(loc Location) (string, error) {
	if loc.Scope == ScopeProject {
		return filepath.Join(loc.Project, ".agents", "mcp_config.json"), nil
	}
	return agent.AntigravityMCPConfigPath()
}

type antigravityConfig struct {
	path    string
	data    []byte
	root    map[string]json.RawMessage
	servers map[string]map[string]any
}

func readAntigravityConfig(path string) (antigravityConfig, error) {
	cfg := antigravityConfig{
		path: path, root: map[string]json.RawMessage{}, servers: map[string]map[string]any{},
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	cfg.data = data
	if len(bytes.TrimSpace(data)) == 0 {
		return cfg, nil
	}
	if err := json.Unmarshal(data, &cfg.root); err != nil || cfg.root == nil {
		return cfg, fmt.Errorf("%s 必须是有效的 JSON 对象", path)
	}
	if raw, ok := cfg.root["mcpServers"]; ok {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&cfg.servers); err != nil || cfg.servers == nil {
			return cfg, fmt.Errorf("%s 中的 mcpServers 必须是 JSON 对象", path)
		}
	}
	return cfg, nil
}

func (cfg antigravityConfig) write() error {
	servers, err := json.Marshal(cfg.servers)
	if err != nil {
		return err
	}
	cfg.root["mcpServers"] = servers
	out, err := json.MarshalIndent(cfg.root, "", "  ")
	if err != nil {
		return err
	}

	path, err := filepath.EvalSymlinks(cfg.path)
	if os.IsNotExist(err) {
		if _, linkErr := os.Lstat(cfg.path); !os.IsNotExist(linkErr) {
			return fmt.Errorf("无法解析 Antigravity 配置路径 %s: %w", cfg.path, err)
		}
		path = cfg.path
	} else if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".hatch-mcp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(append(out, '\n'))
	closeErr := tmp.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}

	current, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if (cfg.data == nil) != os.IsNotExist(err) || !bytes.Equal(current, cfg.data) {
		return fmt.Errorf("Antigravity 配置已变更，请刷新后重试")
	}
	if err := fsutil.BackupIfExists(path); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func specFromAntigravity(body map[string]any) (Spec, bool) {
	spec := SpecFromClaude(body)
	if url := str(body["serverUrl"]); url != "" {
		spec.URL = url
		spec.Transport = TransportHTTP
	}
	if timeout, ok := body["timeoutSeconds"].(json.Number); ok {
		seconds, _ := timeout.Int64()
		spec.ToolTimeoutSec = int(seconds)
	} else {
		spec.ToolTimeoutSec = intValue(body["timeoutSeconds"])
	}
	delete(spec.Extra, "serverUrl")
	delete(spec.Extra, "timeoutSeconds")
	delete(spec.Extra, "disabled")
	return spec.Normalize(), body["disabled"] != true
}

func antigravityJSON(spec Spec, enabled, keepExtra bool) (map[string]any, error) {
	if spec.Transport != TransportHTTP && spec.Transport != TransportStdio {
		return nil, fmt.Errorf("Antigravity 仅支持 stdio 和 streamable HTTP")
	}
	body := ClaudeJSON(spec, keepExtra)
	delete(body, "type")
	delete(body, "disabled")
	if spec.Transport == TransportHTTP {
		body["serverUrl"] = body["url"]
		delete(body, "url")
	}
	if spec.ToolTimeoutSec > 0 {
		body["timeoutSeconds"] = spec.ToolTimeoutSec
	}
	if !enabled {
		body["disabled"] = true
	}
	return body, nil
}
