package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"hatch/core/fsutil"
)

type ScriptType string

const (
	TypeOneshot ScriptType = "oneshot"
	TypeService ScriptType = "service"
)

type ArgDef struct {
	Name     string `json:"name"`
	Flag     string `json:"flag"`
	Default  string `json:"default"`
	Required bool   `json:"required"`
}

// CommandPreset is a saved named invocation of a script with fixed arguments.
type CommandPreset struct {
	Name string `json:"name"` // display name, e.g. "2026年4月日报"
	Args string `json:"args"` // space-separated args string
}

type ScriptMeta struct {
	Path             string            `json:"path"`
	Name             string            `json:"name"`
	Desc             string            `json:"desc"`
	Type             ScriptType        `json:"type"`
	Language         string            `json:"language"`
	Commands         []string          `json:"commands"`
	PidFile          string            `json:"pidFile"`
	Args             []ArgDef          `json:"args"`
	Presets          []CommandPreset   `json:"presets,omitempty"`
	Tags             []string          `json:"tags"`
	Env              map[string]string `json:"env,omitempty"`              // v1.1: per-script env overrides
	NotifyOnDone     bool              `json:"notifyOnDone,omitempty"`     // v1.1: send macOS notification when oneshot completes
	ScheduleOverride bool              `json:"scheduleOverride,omitempty"` // explicit empty schedule disables the header schedule
	Schedule         string            `json:"schedule,omitempty"`         // v1.2: scheduler spec (@every 30s / @daily HH:MM / @hourly :MM)
	Requires         []string          `json:"requires,omitempty"`         // v1.2: required CLI commands
	HealthURL        string            `json:"healthUrl,omitempty"`        // v1.2: health-check URL for service scripts
	PreScripts       []string          `json:"preScripts,omitempty"`       // v1.3: scripts to run (in order) before this one; failure aborts
	Favorite         bool              `json:"favorite,omitempty"`         // pinned to the top of the workbench list
	LastRunAt        int64             `json:"lastRunAt"`
	UpdatedAt        int64             `json:"updatedAt"`
}

type Directory struct {
	Path        string `json:"path"`
	IsScriptDir bool   `json:"isScriptDir"`
	ExportName  string `json:"exportName"`
}

type ExportVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// Kind is "var" (plain export) or "path" (also appended to PATH).
	// Empty means legacy: treated as "path" when Value looks like a path.
	Kind   string `json:"kind,omitempty"`
	Secret bool   `json:"secret,omitempty"` // UI masks the value; still written to ~/.zshrc
	Note   string `json:"note,omitempty"`
}

// InPath reports whether the export is appended to PATH in the zshrc block.
func (e ExportVar) InPath() bool {
	switch e.Kind {
	case "path":
		return true
	case "var":
		return false
	}
	v := strings.TrimSpace(e.Value)
	return strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~/") || strings.HasPrefix(v, "$")
}

type AIConfig struct {
	UserSetEnabled  bool   `json:"userSetEnabled,omitempty"`
	Enabled         bool   `json:"enabled"`
	BaseURL         string `json:"baseUrl"`
	APIKey          string `json:"apiKey"`
	Model           string `json:"model"`
	TraceRetainDays int    `json:"traceRetainDays,omitempty"` // 0 → default (3)
}

// DataRetention controls automatic cleanup of generated data.
type DataRetention struct {
	RunsRetainDays  int `json:"runsRetainDays,omitempty"`  // 0 → default (14)
	RunsKeepPerName int `json:"runsKeepPerName,omitempty"` // 0 → default (50)
}

// MemoSettings controls where memo attachments are copied and when Hatch may
// clean up managed attachment files.
type MemoSettings struct {
	FilesDir    string `json:"filesDir,omitempty"`
	RetainDays  int    `json:"retainDays,omitempty"`  // 0 → default (90)
	AutoCleanup bool   `json:"autoCleanup,omitempty"` // false keeps records but skips file pruning
}

// AIProvider represents one named AI backend connection.
type AIProvider struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
	Model   string `json:"model"`
}

func completeCredentials(baseURL, apiKey, model string) bool {
	return strings.TrimSpace(baseURL) != "" && strings.TrimSpace(apiKey) != "" && strings.TrimSpace(model) != ""
}

func (p AIProvider) Complete() bool {
	return strings.TrimSpace(p.ID) != "" && completeCredentials(p.BaseURL, p.APIKey, p.Model)
}

func (c *Config) HasCompleteAI() bool {
	if completeCredentials(c.AI.BaseURL, c.AI.APIKey, c.AI.Model) {
		return true
	}
	for _, p := range c.AIProviders {
		if p.Complete() {
			return true
		}
	}
	return false
}

// DocLink is a quick-access reference to a local document file.
type DocLink struct {
	Path  string `json:"path"`
	Label string `json:"label"`
}

// AgentPreset is a named assistant model and effort combination.
type AgentPreset struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Model       string `json:"model"`
	EffortLevel string `json:"effortLevel"`
}

type ClaudeCodePreset = AgentPreset
type CodexPreset = AgentPreset

// AntigravityPreset always selects a model. Empty mode/permission and an
// omitted sandbox override preserve those settings when the preset is applied.
type AntigravityPreset struct {
	ID                    string `json:"id"`
	Name                  string `json:"name"`
	Model                 string `json:"model"`
	AgentMode             string `json:"agentMode,omitempty"`
	ToolPermission        string `json:"toolPermission,omitempty"`
	EnableTerminalSandbox *bool  `json:"enableTerminalSandbox,omitempty"`
}

// LegacyMCPServer is the pre-redesign Hatch MCP registry entry. Only read so
// servers that were never synced to a client can be offered as drafts once.
type LegacyMCPServer struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Description       string            `json:"description,omitempty"`
	Transport         string            `json:"transport"` // stdio | http
	Command           string            `json:"command,omitempty"`
	Args              []string          `json:"args,omitempty"`
	Cwd               string            `json:"cwd,omitempty"`
	URL               string            `json:"url,omitempty"`
	Env               map[string]string `json:"env,omitempty"`
	HTTPHeaders       map[string]string `json:"httpHeaders,omitempty"`
	BearerTokenEnvVar string            `json:"bearerTokenEnvVar,omitempty"`
	StartupTimeoutSec int               `json:"startupTimeoutSec,omitempty"`
	ToolTimeoutSec    int               `json:"toolTimeoutSec,omitempty"`
	EnabledInClaude   bool              `json:"enabledInClaude,omitempty"`
	EnabledInCodex    bool              `json:"enabledInCodex,omitempty"`
}

// MCPMeta is Hatch's thin overlay on one MCP server name. Server definitions
// themselves live only in the client config files (Claude / Codex).
type MCPMeta struct {
	Name      string              `json:"name"`
	Origin    string              `json:"origin,omitempty"` // paste | registry:<name> | catalog:<id> | copy:<loc>
	Notes     string              `json:"notes,omitempty"`
	Parked    map[string]string   `json:"parked,omitempty"`    // location key -> raw entry JSON stashed while disabled
	LastProbe map[string]MCPProbe `json:"lastProbe,omitempty"` // location key -> last live probe
}

// MCPProbe is the result of Hatch connecting to a server as an MCP client.
type MCPProbe struct {
	Status          string    `json:"status"` // ok | failed | auth_required | timeout | unsupported
	Summary         string    `json:"summary"`
	ServerName      string    `json:"serverName,omitempty"`
	ServerVersion   string    `json:"serverVersion,omitempty"`
	ProtocolVersion string    `json:"protocolVersion,omitempty"`
	Tools           []MCPTool `json:"tools,omitempty"`
	LatencyMs       int64     `json:"latencyMs,omitempty"`
	StderrTail      string    `json:"stderrTail,omitempty"`
	CheckedAt       int64     `json:"checkedAt,omitempty"`
}

// MCPTool is one entry from a server's tools/list.
type MCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// HookDef represents one command hook managed by Hatch. A single definition is
// authored once and synced to Claude Code (~/.claude/settings.json) and/or Codex
// (~/.codex/hooks.json), where Hatch-owned handlers carry a "hatchId" marker.
type HookDef struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Description     string   `json:"description,omitempty"`
	Event           string   `json:"event"`             // PreToolUse | PostToolUse | SessionStart | ...
	Matcher         string   `json:"matcher,omitempty"` // tool/source filter; empty = match all
	Command         string   `json:"command"`           // shell command or executable (type is always "command")
	Args            []string `json:"args,omitempty"`    // exec-form arguments; when set, no shell
	Timeout         int      `json:"timeout,omitempty"` // seconds; 0 = tool default
	StatusMessage   string   `json:"statusMessage,omitempty"`
	EnabledInClaude bool     `json:"enabledInClaude,omitempty"`
	EnabledInCodex  bool     `json:"enabledInCodex,omitempty"`
	UpdatedAt       int64    `json:"updatedAt,omitempty"`
}

// Modules toggles the top-level UI modules (header tabs). A missing key in
// config.json means "shown", so older config files keep every module visible.
//
//	"modules": {"workbench": true, "ai": true, "vpn": false, "memo": true}
type Modules struct {
	Workbench bool `json:"workbench"` // 🗂 工作台
	AI        bool `json:"ai"`        // ✦ AI
	VPN       bool `json:"vpn"`       // 🔒 VPN
	Memo      bool `json:"memo"`      // ✓ 备忘录
	Host      bool `json:"host"`      // 主机监控
}

// DefaultModules shows every module.
func DefaultModules() Modules {
	return Modules{Workbench: true, AI: true, VPN: true, Memo: true, Host: true}
}

// Normalized guarantees at least one visible module (the workbench) so the
// window is never empty.
func (m Modules) Normalized() Modules {
	if !m.Workbench && !m.AI && !m.VPN && !m.Memo && !m.Host {
		m.Workbench = true
	}
	return m
}

type Preferences struct {
	OnboardingDone bool   `json:"onboardingDone,omitempty"`
	DefaultTab     string `json:"defaultTab,omitempty"`
	CloseBehavior  string `json:"closeBehavior,omitempty"`
	ShowWatermark  bool   `json:"showWatermark,omitempty"`
}

func (p Preferences) Normalized() Preferences {
	switch p.DefaultTab {
	case "scripts", "ai", "vpn", "host", "memo":
	default:
		p.DefaultTab = "scripts"
	}
	switch p.CloseBehavior {
	case "smart", "hide", "quit":
	default:
		p.CloseBehavior = "smart"
	}
	return p
}

type Config struct {
	readOnly                error
	Preferences             Preferences           `json:"preferences,omitempty"`
	Host                    HostSettings          `json:"host,omitempty"`
	Modules                 Modules               `json:"modules"`
	Directories             []Directory           `json:"directories"`
	Exports                 []ExportVar           `json:"exports"`
	OverrideMeta            map[string]ScriptMeta `json:"overrideMeta"`
	ZshrcAnnotations        map[string]string     `json:"zshrcAnnotations,omitempty"`
	AI                      AIConfig              `json:"ai,omitempty"`
	AutoLaunch              bool                  `json:"autoLaunch,omitempty"`
	TraceLogDir             string                `json:"traceLogDir,omitempty"` // AI call log dir, default: <configDir>/Hatch/traces
	SkillsDir               string                `json:"skillsDir,omitempty"`   // skills master dir, default: <configDir>/Hatch/skills
	DocLinks                []DocLink             `json:"docLinks,omitempty"`
	AIProviders             []AIProvider          `json:"aiProviders,omitempty"`
	ActiveProviderID        string                `json:"activeProviderId,omitempty"`
	PromptTemplates         map[string]string     `json:"promptTemplates,omitempty"`         // v1.2: op -> override system prompt
	Retention               DataRetention         `json:"retention,omitempty"`               // v1.3+: data cleanup policy
	Memo                    MemoSettings          `json:"memo,omitempty"`                    // v1.4+: memo attachment storage policy
	VPNAppDir               string                `json:"vpnAppDir,omitempty"`               // Clash Verge Rev data dir (default: auto-detect)
	VPNBackupDir            string                `json:"vpnBackupDir,omitempty"`            // VPN backup dir (default: Hatch/vpn-backups)
	ClaudeCodePresets       []ClaudeCodePreset    `json:"claudeCodePresets,omitempty"`       // saved model+effort presets
	ClaudeCodePresetsSeeded bool                  `json:"claudeCodePresetsSeeded,omitempty"` // true after first default preset seed
	CodexPresets            []CodexPreset         `json:"codexPresets,omitempty"`            // saved model+effort presets
	CodexPresetsSeeded      bool                  `json:"codexPresetsSeeded,omitempty"`      // true after first default preset seed
	ScriptOrders            map[string][]string   `json:"scriptOrders,omitempty"`            // dirPath -> ordered script paths
	LegacyMCPServers        []LegacyMCPServer     `json:"mcpServers,omitempty"`              // pre-redesign registry; drained as drafts are applied or discarded
	MCPMeta                 []MCPMeta             `json:"mcpMeta,omitempty"`                 // per-name overlay: origin, parked entries, last probe
	Hooks                   []HookDef             `json:"hooks,omitempty"`                   // command hook registry managed by Hatch
	HooksSeeded             bool                  `json:"hooksSeeded,omitempty"`             // true after the default hook is seeded once

	AntigravityPresets       []AntigravityPreset `json:"antigravityPresets,omitempty"`
	AntigravityPresetsSeeded bool                `json:"antigravityPresetsSeeded,omitempty"`
}

func defaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Hatch", "config.json"), nil
}

// Default returns an empty config with every module visible.
func Default() *Config {
	return &Config{Modules: DefaultModules(), OverrideMeta: map[string]ScriptMeta{}}
}

func degraded(err error) (*Config, error) {
	cfg := Default()
	cfg.readOnly = err
	return cfg, err
}

func Load() (*Config, error) {
	path, err := defaultPath()
	if err != nil {
		return degraded(err)
	}

	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Default(), nil
	}
	if err != nil {
		return degraded(err)
	}

	// Unmarshal over defaults so absent keys (e.g. a missing "modules" entry
	// or one module key) keep their default values.
	cfg := Config{Modules: DefaultModules()}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return degraded(fsutil.CorruptCopy(path, data, err))
	}
	if strings.TrimSpace(string(data)) == "null" {
		return degraded(fsutil.CorruptCopy(path, data, fmt.Errorf("expected config object")))
	}
	if cfg.OverrideMeta == nil {
		cfg.OverrideMeta = map[string]ScriptMeta{}
	}
	// Older configs omitted switch intent. Both startup and backup restore
	// load here, before any provider migration or edit can erase this evidence.
	if !cfg.AI.Enabled && !cfg.AI.UserSetEnabled && cfg.HasCompleteAI() {
		cfg.AI.UserSetEnabled = true
	}
	return &cfg, nil
}

// LoadModules re-reads only the "modules" section from config.json, so edits
// made in an external editor apply without restarting Hatch.
func LoadModules() (Modules, error) {
	path, err := defaultPath()
	if err != nil {
		return DefaultModules(), err
	}
	return readModules(path)
}

func readModules(path string) (Modules, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return DefaultModules(), err
	}
	if strings.TrimSpace(string(data)) == "null" {
		return DefaultModules(), fmt.Errorf("expected config object")
	}
	wrapper := Config{Modules: DefaultModules()}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return DefaultModules(), err
	}
	return wrapper.Modules, nil
}

// ReadOnlyError reports a failed load without changing the JSON surface.
func (c *Config) ReadOnlyError() error { return c.readOnly }
