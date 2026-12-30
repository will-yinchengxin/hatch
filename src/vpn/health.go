package vpn

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hatch/core/strutil"
)

// CheckHealth evaluates one snapshot of the VPN configuration and core API.
func (m Manager) CheckHealth() HealthReport {
	dir, check, summary := m.checkHealthDirectory()
	if summary != "" {
		return HealthReport{Overall: "error", Summary: summary, CoreHealth: HealthCheck{ID: "core-api", Label: "内核接口", Status: "error", Detail: summary}, Checks: []HealthCheck{check},
			Actions: []HealthAction{{Label: "检查目录设置", Tab: "overview", Anchor: "vpn-directory-settings"}}}
	}
	data, readErr := os.ReadFile(filepath.Join(dir, "profiles.yaml"))
	profiles, profilesErr := parseProfiles(data, readErr)
	status, live := m.readStatusSnapshot(dir, data)
	core, node, api := checkCoreAPI(status, live)
	checks := []HealthCheck{check, checkHealthProfile(profiles, profilesErr), checkHealthMode(status), core, node}
	if status.ExpireAt > 0 {
		checks = append(checks, checkHealthExpiry(time.Now(), status.ExpireAt))
	}
	backups := m.ListBackups()
	checks = append(checks, checkHealthBackup(backups))
	report := summarizeHealth(checks)
	report.CoreHealth = api
	if len(backups) == 0 {
		report.Actions = []HealthAction{{Label: "创建备份", Tab: "backup"}}
	} else {
		report.LastBackup = backups[0].Path
	}
	return report
}

func (m Manager) checkHealthDirectory() (string, HealthCheck, string) {
	dir, dirErr := m.DataDir()
	if m.AppDir != "" {
		if fi, err := os.Stat(m.AppDir); err != nil || !fi.IsDir() {
			return "", HealthCheck{
				ID:         "app-dir",
				Label:      "Clash 数据目录",
				Status:     "error",
				Detail:     "手动设置的数据目录不可用: " + m.AppDir,
				Suggestion: "在“体检 → 数据目录配置”里清空该路径使用自动检测，或填写正确的数据目录。",
			}, "手动设置的 Clash Verge Rev 数据目录不可用。"
		}
	}
	if dirErr != nil {
		return "", HealthCheck{
			ID:         "app-dir",
			Label:      "Clash 数据目录",
			Status:     "error",
			Detail:     dirErr.Error(),
			Suggestion: "先安装并启动 Clash Verge Rev，或在“体检 → 数据目录配置”里填写正确的数据目录。",
		}, "未找到 Clash Verge Rev 配置，Hatch 还不能读取 VPN 状态。"
	}
	return dir, HealthCheck{
		ID:     "app-dir",
		Label:  "Clash 数据目录",
		Status: "ok",
		Detail: dir,
	}, ""
}

func checkHealthProfile(profiles []Profile, profilesErr error) HealthCheck {
	if profilesErr != nil {
		return HealthCheck{
			ID:         "profile",
			Label:      "当前订阅",
			Status:     "error",
			Detail:     profilesErr.Error(),
			Suggestion: "打开 Clash Verge Rev 检查 Profile 列表，或从备份恢复配置。",
		}
	}
	current := ""
	for _, p := range profiles {
		if p.IsCurrent {
			current = strutil.OrDefault(p.Name, p.UID)
			break
		}
	}
	if current == "" {
		return HealthCheck{
			ID:         "profile",
			Label:      "当前订阅",
			Status:     "warn",
			Detail:     fmt.Sprintf("检测到 %d 个 Profile，但没有激活项。", len(profiles)),
			Suggestion: "在 Clash Verge Rev 里选择一个可用 Profile。",
		}
	}
	return HealthCheck{
		ID:     "profile",
		Label:  "当前订阅",
		Status: "ok",
		Detail: current,
	}
}

func checkHealthMode(status Status) HealthCheck {
	if !status.SystemProxyEnabled && !status.TUNEnabled {
		return HealthCheck{
			ID:         "mode",
			Label:      "代理模式",
			Status:     "warn",
			Detail:     "系统代理和 TUN 都未开启。",
			Suggestion: "如果浏览器无法访问外网，请在 Clash Verge Rev 中开启系统代理或 TUN。",
		}
	}
	mode := []string{}
	if status.SystemProxyEnabled {
		mode = append(mode, "系统代理")
	}
	if status.TUNEnabled {
		mode = append(mode, "TUN")
	}
	return HealthCheck{
		ID:     "mode",
		Label:  "代理模式",
		Status: "ok",
		Detail: strings.Join(mode, " + "),
	}
}

// Keep the connection and live-node rows distinct for existing clients.
// CoreHealth summarizes all three endpoints, even when a cached node exists.
func checkCoreAPI(status Status, live liveStatusResponses) (HealthCheck, HealthCheck, HealthCheck) {
	core := HealthCheck{ID: "core", Label: "Clash 核心连接", Status: "ok", Detail: "可读取内核版本和配置。"}
	node := checkHealthNode(status)
	api := HealthCheck{ID: "core-api", Label: "内核接口", Status: "ok", Detail: "可读取内核版本、配置和实时节点。"}
	var problems []string
	failure := func(path string, err error) string {
		if err != nil {
			return fmt.Sprintf("%s 读取失败：%v", path, err)
		}
		return path + " 返回的数据无效"
	}
	if live.versionErr != nil || !status.CoreOnline {
		problems = append(problems, failure("/version", live.versionErr))
	}
	var cfg map[string]json.RawMessage
	if live.configsErr != nil || json.Unmarshal(live.configs, &cfg) != nil || len(cfg) == 0 {
		problems = append(problems, failure("/configs", live.configsErr))
	}
	if len(problems) > 0 {
		core.Status, core.Detail, core.Suggestion = "warn", strings.Join(problems, "；"), "请检查 Clash Verge Rev 内核状态后重新体检。"
	}
	if live.proxiesErr != nil {
		node.Status, node.Detail, node.Suggestion = "warn", failure("/proxies", live.proxiesErr), "无法确认实时节点，请检查内核连接后重新体检。"
		problems = append(problems, node.Detail)
	}
	if len(problems) > 0 {
		api.Status, api.Detail = "warn", strings.Join(problems, "；")
	}
	return core, node, api
}

func checkHealthNode(status Status) HealthCheck {
	if status.CurrentNode == "" {
		return HealthCheck{
			ID:         "node",
			Label:      "当前节点",
			Status:     "warn",
			Detail:     "未读到当前代理节点。",
			Suggestion: "打开 Clash Verge Rev 确认节点选择是否正常。",
		}
	}
	return HealthCheck{
		ID:     "node",
		Label:  "当前节点",
		Status: "ok",
		Detail: status.CurrentNode,
	}
}

func checkHealthExpiry(now time.Time, expires int64) HealthCheck {
	days := int(time.Unix(expires, 0).Sub(now).Hours() / 24)
	switch {
	case days < 0:
		return HealthCheck{ID: "subscription", Label: "订阅到期", Status: "error", Detail: "订阅已过期。", Suggestion: "续费或更换可用订阅。"}
	case days <= 7:
		return HealthCheck{ID: "subscription", Label: "订阅到期", Status: "warn", Detail: fmt.Sprintf("约 %d 天后到期。", days), Suggestion: "建议提前续费，避免突然不可用。"}
	default:
		return HealthCheck{ID: "subscription", Label: "订阅到期", Status: "ok", Detail: fmt.Sprintf("约 %d 天后到期。", days)}
	}
}

func checkHealthBackup(backups []BackupInfo) HealthCheck {
	if len(backups) == 0 {
		return HealthCheck{
			ID: "backup", Label: "配置备份", Status: "warn", Detail: "还没有 Hatch 管理的 VPN 备份。",
			Suggestion: "建议先创建一份备份，后续改错配置可以快速恢复。",
		}
	}
	return HealthCheck{ID: "backup", Label: "配置备份", Status: "ok", Detail: filepath.Base(backups[0].Path)}
}

func summarizeHealth(checks []HealthCheck) HealthReport {
	report := HealthReport{Overall: "ok", Checks: checks}
	for _, check := range checks {
		switch check.Status {
		case "error":
			report.Overall = "error"
		case "warn":
			if report.Overall == "ok" {
				report.Overall = "warn"
			}
		}
	}
	switch report.Overall {
	case "ok":
		report.Summary = "VPN 配置看起来正常。"
	case "warn":
		report.Summary = "VPN 可读取，但有几项建议检查。"
	default:
		report.Summary = "VPN 配置存在需要处理的问题。"
	}
	// No "重新体检" action: the health panel header already has that button.
	return report
}
