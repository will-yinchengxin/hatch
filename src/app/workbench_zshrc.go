package app

import (
	"fmt"
	"maps"
	"os"
	"strings"

	"hatch/ai/mcp"
	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/core/macos"
	"hatch/workbench/zshrc"
)

// ─── 工作台 · ~/.zshrc ───────────────────────────────────────────────────────

// ZshrcInfo is returned by CheckZshrc.
type ZshrcInfo struct {
	Shell      string   `json:"shell"`
	IsZsh      bool     `json:"isZsh"`
	ZshrcPath  string   `json:"zshrcPath"`
	HatchLines []string `json:"hatchLines"`
}

// ZshrcApplyResult reports where an approved reorganization was written.
type ZshrcApplyResult struct {
	ZshrcPath  string `json:"zshrcPath"`
	BackupPath string `json:"backupPath"`
}

// CheckZshrc returns current shell info and the Hatch managed block contents.
func (a *App) CheckZshrc() (ZshrcInfo, error) {
	p, err := zshrc.ZshrcPath()
	if err != nil {
		return ZshrcInfo{}, err
	}
	shell := zshrc.CurrentShell()
	lines, _ := zshrc.ReadBlock(p)
	return ZshrcInfo{
		Shell:      shell,
		IsZsh:      strings.HasSuffix(shell, "zsh"),
		ZshrcPath:  p,
		HatchLines: lines,
	}, nil
}

// ParseZshrc reads ~/.zshrc and returns a structured list of entries for display.
func (a *App) ParseZshrc() ([]zshrc.Entry, error) {
	if err := a.waitReady(); err != nil {
		return nil, err
	}
	content, err := readZshrc()
	if err != nil {
		return nil, err
	}
	a.mu.RLock()
	ann := maps.Clone(a.cfg.ZshrcAnnotations)
	a.mu.RUnlock()
	return zshrc.ParseContent(content, ann), nil
}

// SaveZshrcAnnotation persists a user note for a zshrc entry key ("" deletes it).
func (a *App) SaveZshrcAnnotation(key, note string) error {
	return a.updateConfig(func(cfg *config.Config) error {
		if cfg.ZshrcAnnotations == nil {
			cfg.ZshrcAnnotations = make(map[string]string)
		}
		if note == "" {
			delete(cfg.ZshrcAnnotations, key)
		} else {
			cfg.ZshrcAnnotations[key] = note
		}
		return nil
	})
}

// ApplyZshrcOrganization backs up ~/.zshrc and writes the user-approved content
// (typically from SuggestZshrcOrganization).
func (a *App) ApplyZshrcOrganization(content string) (ZshrcApplyResult, error) {
	defer macos.InvalidateCLICache()
	defer mcp.InvalidateLoginEnv()
	if strings.TrimSpace(content) == "" {
		return ZshrcApplyResult{}, fmt.Errorf("整理内容为空")
	}
	p, err := zshrc.ZshrcPath()
	if err != nil {
		return ZshrcApplyResult{}, err
	}
	if _, err := organizationSource(p); err != nil {
		return ZshrcApplyResult{}, err
	}
	backup, err := zshrc.Backup(p)
	if err != nil {
		return ZshrcApplyResult{}, err
	}
	if err := zshrc.WriteContent(p, content); err != nil {
		return ZshrcApplyResult{}, err
	}
	return ZshrcApplyResult{ZshrcPath: p, BackupPath: backup}, nil
}

// ListAliasInventory groups ~/.zshrc entries by type (alias / export / function …).
func (a *App) ListAliasInventory() []zshrc.Group {
	entries, err := a.ParseZshrc()
	if err != nil {
		return nil
	}
	return zshrc.GroupByType(entries)
}

func organizationSource(p string) (string, error) {
	src, err := fsutil.ReadTextFile(p, 24000)
	if err != nil {
		return "", err
	}
	if src.Truncated || src.Binary {
		return "", fmt.Errorf(".zshrc 超过 24000 字节或不是 UTF-8 文本，无法安全全量替换")
	}
	return src.Content, nil
}

func readZshrc() (string, error) {
	p, err := zshrc.ZshrcPath()
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
