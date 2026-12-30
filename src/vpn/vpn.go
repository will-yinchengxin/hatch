// Package vpn reads and edits Clash Verge Rev state for the VPN page: proxy /
// TUN status, live node selections via the core's Unix-socket API, profiles,
// raw config files and zip backups. All paths derive from Manager.
package vpn

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"hatch/core/fsutil"
	"hatch/core/strutil"

	"gopkg.in/yaml.v3"
)

// clashVergeAppID is the Clash Verge Rev data dir name under ~/Library/Application Support.
const clashVergeAppID = "io.github.clash-verge-rev.clash-verge-rev"

// ─── Types ───────────────────────────────────────────────────────────────────

type Profile struct {
	UID       string `json:"uid"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	File      string `json:"file"`
	URL       string `json:"url,omitempty"`
	Updated   int64  `json:"updated"`
	IsCurrent bool   `json:"isCurrent"`
}

type ConfigFile struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Content string `json:"content"`
}

type BackupResult struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	NumFiles int    `json:"numFiles"`
}

type BackupInfo struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedAt int64  `json:"modifiedAt"`
	Kind       string `json:"kind"`
}

type BackupPreview struct {
	Path     string   `json:"path"`
	Valid    bool     `json:"valid"`
	NumFiles int      `json:"numFiles"`
	KeyFiles []string `json:"keyFiles"`
	Warnings []string `json:"warnings"`
}

type Settings struct {
	AppDir      string `json:"appDir"`
	BackupDir   string `json:"backupDir"`
	AppDirIsSet bool   `json:"appDirIsSet"`
	BackupIsSet bool   `json:"backupIsSet"`
}

type PathValidation struct {
	AppDirOK    bool     `json:"appDirOk"`
	BackupDirOK bool     `json:"backupDirOk"`
	Errors      []string `json:"errors"`
	Warnings    []string `json:"warnings"`
}

type ProxyGroup struct {
	Name  string `json:"name"`
	Node  string `json:"node"`
	Delay int    `json:"delay"` // ms of the selected node's last probe; 0 unknown, -1 failed
	Type  string `json:"type"`  // select | url-test | fallback | load-balance
}

type Status struct {
	SystemProxyEnabled bool         `json:"systemProxyEnabled"`
	TUNEnabled         bool         `json:"tunEnabled"`
	TUNInterface       string       `json:"tunInterface"`     // e.g. "utun3: 198.18.0.1"
	TUNExcludedCIDRs   []string     `json:"tunExcludedCidrs"` // from clash-verge.yaml tun config
	CurrentGroup       string       `json:"currentGroup"`     // primary proxy group name
	CurrentNode        string       `json:"currentNode"`      // selected node label
	ProxyGroups        []ProxyGroup `json:"proxyGroups"`      // all proxy group selections
	ExpireAt           int64        `json:"expireAt"`
	Upload             int64        `json:"upload"`
	Download           int64        `json:"download"`
	Total              int64        `json:"total"`
	// Live core data (empty when the core API is unreachable)
	CoreOnline      bool   `json:"coreOnline"`
	CoreVersion     string `json:"coreVersion"`
	Mode            string `json:"mode"` // rule | global | direct
	Connections     int    `json:"connections"`
	SessionUpload   int64  `json:"sessionUpload"` // since the core started
	SessionDownload int64  `json:"sessionDownload"`
	NodeDelay       int    `json:"nodeDelay"` // current node, same convention as ProxyGroup.Delay
}

type CurrentIP struct {
	IP      string `json:"ip"`
	Country string `json:"country"`
	Region  string `json:"region"`
	City    string `json:"city"`
	Org     string `json:"org"`
	Source  string `json:"source,omitempty"`
	Error   string `json:"error,omitempty"`
}

type HealthCheck struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Status     string `json:"status"` // ok | warn | error
	Detail     string `json:"detail"`
	Suggestion string `json:"suggestion,omitempty"`
}

type HealthAction struct {
	Label  string `json:"label"`
	Tab    string `json:"tab,omitempty"`
	Anchor string `json:"anchor,omitempty"`
}

type HealthReport struct {
	CoreHealth HealthCheck    `json:"coreHealth"`
	Overall    string         `json:"overall"` // ok | warn | error
	Summary    string         `json:"summary"`
	Checks     []HealthCheck  `json:"checks"`
	Actions    []HealthAction `json:"actions"`
	LastBackup string         `json:"lastBackup,omitempty"`
}

// ─── Manager ─────────────────────────────────────────────────────────────────

// Manager is configured from config.VPNAppDir / config.VPNBackupDir; empty
// fields mean auto-detect / default.
type Manager struct {
	AppDir    string
	BackupDir string
	sockets   []string // tests only: replaces core socket discovery
	// tests only: skip `verge-mihomo -t` (fixtures have no geodata)
	skipCoreCheck bool
	proxyProbe    func() (enabled, ok bool) // injected macOS probe for isolated managers
}

// DefaultAppDir is the auto-detected Clash Verge Rev data dir.
func DefaultAppDir() string {
	cfgDir, _ := os.UserConfigDir()
	return filepath.Join(cfgDir, clashVergeAppID)
}

// DefaultBackupDir is ~/Library/Application Support/Hatch/vpn-backups.
func DefaultBackupDir() string {
	return fsutil.AppDataPath("vpn-backups")
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

// DataDir auto-detects only when the user has not selected an instance.
func (m Manager) DataDir() (string, error) {
	dir := m.AppDir
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("无法定位用户配置目录: %w", err)
		}
		dir = filepath.Join(base, clashVergeAppID)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("Clash Verge Rev 数据目录不可用 %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("Clash Verge Rev 数据目录不是文件夹: %s", dir)
	}
	return dir, nil
}

// EnsureBackupDir returns (and creates) the configured or default backup dir.
func (m Manager) EnsureBackupDir() (string, error) {
	return fsutil.EnsureDir(strutil.OrDefault(m.BackupDir, DefaultBackupDir()))
}

func safeProfilePath(uid string) bool {
	// Block path traversal; allow dots (extensions like .yaml, .js are fine)
	return !strings.Contains(uid, "..") && !strings.ContainsAny(uid, "/\\")
}

// validateYAML rejects content that is not parseable YAML, so a stray typo
// cannot be written back and silently break the Clash core on next reload.
func validateYAML(content string) error {
	if strings.TrimSpace(content) == "" {
		return nil
	}
	var v interface{}
	if err := yaml.Unmarshal([]byte(content), &v); err != nil {
		return fmt.Errorf("YAML 格式错误，未保存: %w", err)
	}
	return nil
}

// ─── Settings ────────────────────────────────────────────────────────────────

// ResolvedSettings returns the effective dirs and whether each was set by hand.
func (m Manager) ResolvedSettings() Settings {
	return Settings{
		AppDir:      strutil.OrDefault(m.AppDir, DefaultAppDir()),
		BackupDir:   strutil.OrDefault(m.BackupDir, DefaultBackupDir()),
		AppDirIsSet: m.AppDir != "",
		BackupIsSet: m.BackupDir != "",
	}
}

// ValidatePaths checks candidate dirs (empty = current effective value).
func (m Manager) ValidatePaths(appDir, backupDir string) PathValidation {
	appDir = strings.TrimSpace(appDir)
	backupDir = strings.TrimSpace(backupDir)
	settings := m.ResolvedSettings()
	if appDir == "" {
		appDir = settings.AppDir
	}
	if backupDir == "" {
		backupDir = settings.BackupDir
	}

	var result PathValidation
	if fi, err := os.Stat(appDir); err != nil {
		result.Errors = append(result.Errors, "Clash Verge Rev 数据目录不存在: "+appDir)
	} else if !fi.IsDir() {
		result.Errors = append(result.Errors, "Clash Verge Rev 数据目录不是文件夹: "+appDir)
	} else {
		result.AppDirOK = true
		for _, name := range []string{"verge.yaml", "profiles.yaml"} {
			if _, err := os.Stat(filepath.Join(appDir, name)); err != nil {
				result.Warnings = append(result.Warnings, "未找到 "+name+"，请确认这是 Clash Verge Rev 数据目录。")
			}
		}
	}

	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		result.Errors = append(result.Errors, "备份目录不可创建: "+err.Error())
	} else {
		testPath := filepath.Join(backupDir, ".hatch-write-test")
		if err := os.WriteFile(testPath, []byte("ok"), 0o600); err != nil {
			result.Errors = append(result.Errors, "备份目录不可写: "+err.Error())
		} else {
			_ = os.Remove(testPath)
			result.BackupDirOK = true
		}
	}

	return result
}
