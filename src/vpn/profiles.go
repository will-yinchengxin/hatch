package vpn

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"hatch/core/fsutil"

	"gopkg.in/yaml.v3"
)

// ─── Profiles, config files & backups ─────────────────────────────────────────

// GetVPNAppDir returns the effective Clash Verge Rev application data directory path.
func (m Manager) EffectiveAppDir() string {
	dir, err := m.DataDir()
	if err != nil {
		return ""
	}
	return dir
}

// GetVPNProfiles parses profiles.yaml and returns all profiles with isCurrent marked.
func (m Manager) Profiles() ([]Profile, error) {
	dir, err := m.DataDir()
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(filepath.Join(dir, "profiles.yaml"))
	return parseProfiles(data, err)
}

func parseProfiles(data []byte, err error) ([]Profile, error) {
	if err != nil {
		return nil, fmt.Errorf("读取 profiles.yaml 失败: %w", err)
	}

	var raw struct {
		Current string `yaml:"current"`
		Items   []struct {
			UID     string `yaml:"uid"`
			Type    string `yaml:"type"`
			Name    string `yaml:"name"`
			File    string `yaml:"file"`
			URL     string `yaml:"url"`
			Updated int64  `yaml:"updated"`
		} `yaml:"items"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("解析 profiles.yaml 失败: %w", err)
	}

	profiles := make([]Profile, 0, len(raw.Items))
	for _, item := range raw.Items {
		profiles = append(profiles, Profile{
			UID:       item.UID,
			Type:      item.Type,
			Name:      item.Name,
			File:      item.File,
			URL:       item.URL,
			Updated:   item.Updated,
			IsCurrent: item.UID == raw.Current,
		})
	}
	return profiles, nil
}

// GetVPNConfigFile reads one of the named config files from the Clash Verge Rev directory.
func (m Manager) ReadConfigFile(name string) (ConfigFile, error) {
	allowed := map[string]bool{
		"verge.yaml":       true,
		"config.yaml":      true,
		"dns_config.yaml":  true,
		"profiles.yaml":    true,
		"clash-verge.yaml": true,
	}
	if !allowed[name] {
		return ConfigFile{}, fmt.Errorf("不允许访问的配置文件: %s", name)
	}

	dir, err := m.DataDir()
	if err != nil {
		return ConfigFile{}, err
	}

	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ConfigFile{Name: name, Path: path, Content: ""}, nil
		}
		return ConfigFile{}, fmt.Errorf("读取 %s 失败: %w", name, err)
	}
	return ConfigFile{Name: name, Path: path, Content: string(data)}, nil
}

// SaveVPNConfigFile writes content back to a named config file, creating a .bak first.
func (m Manager) WriteConfigFile(name, content string) error {
	rulesWriteMu.Lock()
	defer rulesWriteMu.Unlock()
	defer m.beginStatusChange()()
	allowed := map[string]bool{
		"verge.yaml":       true,
		"config.yaml":      true,
		"dns_config.yaml":  true,
		"profiles.yaml":    true,
		"clash-verge.yaml": true,
	}
	if !allowed[name] {
		return fmt.Errorf("不允许写入的配置文件: %s", name)
	}
	// All managed config files are YAML; reject broken content before overwriting.
	if err := validateYAML(content); err != nil {
		return err
	}

	dir, err := m.DataDir()
	if err != nil {
		return err
	}

	path := filepath.Join(dir, name)
	if err := fsutil.BackupIfExists(path); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

// GetVPNProfileContent reads the raw content of a profile file by its file name.
func (m Manager) ReadProfile(filename string) (string, error) {
	if !safeProfilePath(filename) {
		return "", fmt.Errorf("非法 profile 文件名: %s", filename)
	}

	dir, err := m.DataDir()
	if err != nil {
		return "", err
	}

	profilesDir := filepath.Join(dir, "profiles")

	// If caller passes the full filename (e.g. "rHWynz2rOL7z.yaml"), try directly first
	if data, err := os.ReadFile(filepath.Join(profilesDir, filename)); err == nil {
		return string(data), nil
	}
	// Fallback: try appending extensions (uid without extension)
	for _, ext := range []string{".yaml", ".js"} {
		if data, err := os.ReadFile(filepath.Join(profilesDir, filename+ext)); err == nil {
			return string(data), nil
		}
	}
	return "", fmt.Errorf("未找到 profile 文件: %s", filename)
}

// SaveVPNProfileContent writes updated content to a profile file.
func (m Manager) WriteProfile(filename, content string) error {
	rulesWriteMu.Lock()
	defer rulesWriteMu.Unlock()
	defer m.beginStatusChange()()
	if !safeProfilePath(filename) {
		return fmt.Errorf("非法 profile 文件名: %s", filename)
	}

	dir, err := m.DataDir()
	if err != nil {
		return err
	}

	profilesDir := filepath.Join(dir, "profiles")
	targetPath := filepath.Join(profilesDir, filename)

	// If exact path doesn't exist, try with extensions
	if _, err := os.Stat(targetPath); os.IsNotExist(err) {
		for _, ext := range []string{".yaml", ".js"} {
			candidate := filepath.Join(profilesDir, filename+ext)
			if _, err := os.Stat(candidate); err == nil {
				targetPath = candidate
				break
			}
		}
	}

	// Validate YAML profiles before writing; script (.js) profiles are skipped.
	lower := strings.ToLower(targetPath)
	if strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml") {
		if err := validateYAML(content); err != nil {
			return err
		}
	}

	if err := fsutil.BackupIfExists(targetPath); err != nil {
		return err
	}
	return os.WriteFile(targetPath, []byte(content), 0o644)
}
