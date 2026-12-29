package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"hatch/ai/agent"
	"hatch/core/config"
	"hatch/core/macos"
)

// ─── AI · 助手（Claude Code / Codex / Antigravity） ───────────────────────

// GetClaudeCodeStatus reports claude CLI install/version, VPN tunnel state and
// cached rate-limit usage.
func (a *App) GetClaudeCodeStatus() agent.ClaudeCodeStatus { return agent.ClaudeStatus() }

// RefreshClaudeUsage sends a one-line Haiku prompt through the claude CLI to
// pull fresh 5h/7d rate limits into the statusline cache, then returns the
// updated status.
func (a *App) RefreshClaudeUsage() (agent.ClaudeCodeStatus, error) {
	macos.InvalidateCLICache()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := agent.RefreshClaudeUsage(ctx); err != nil {
		return agent.ClaudeStatus(), err
	}
	return agent.ClaudeStatus(), nil
}

// GetCodexUsageStatus reports codex CLI install/version and the latest local
// rate-limit snapshot.
func (a *App) GetCodexUsageStatus() agent.CodexUsageStatus { return agent.CodexStatus() }

// GetAntigravityStatus reports whether agy is installed and its version.
func (a *App) GetAntigravityStatus() agent.AssistantCLIStatus { return agent.AntigravityStatus() }

// GetAntigravityUsage reports live quota windows for each Antigravity model group.
func (a *App) GetAntigravityUsage() ([]agent.AntigravityUsageGroup, error) {
	return agent.FetchAntigravityUsage(a.runtimeContext())
}

// InstallAssistantCLI installs a missing assistant CLI and verifies its version.
func (a *App) InstallAssistantCLI(name string) (string, error) {
	return agent.InstallAssistantCLI(a.runtimeContext(), name)
}

func (a *App) GetAntigravityConfig() (agent.AntigravityConfig, error) {
	return agent.ReadAntigravityConfig()
}

func (a *App) SaveAntigravityConfig(content, revision string) (agent.AntigravityConfig, error) {
	return agent.SaveAntigravityConfig(content, revision)
}

func (a *App) SetAntigravityModel(model, revision string) (agent.AntigravityConfig, error) {
	return agent.SetAntigravityModel(model, revision)
}

func (a *App) UpdateAntigravitySettings(patch agent.AntigravitySettingsPatch, revision string) (agent.AntigravityConfig, error) {
	return agent.UpdateAntigravitySettings(patch, revision)
}

func (a *App) RemoveAntigravityTrustedWorkspace(path, revision string) (agent.AntigravityConfig, error) {
	return agent.RemoveAntigravityTrustedWorkspace(path, revision)
}

func (a *App) AntigravityRemoteControl(action string) (agent.AntigravityRemoteStatus, error) {
	return agent.AntigravityRemoteControl(a.runtimeContext(), action)
}

func (a *App) UpdateAntigravityCLI() (string, error) {
	defer macos.InvalidateCLICache()
	return agent.UpdateAntigravityCLI(a.runtimeContext())
}

func (a *App) ListAntigravityModels() ([]string, error) {
	return agent.ListAntigravityModels(a.runtimeContext())
}

// GetClaudeSettings returns the raw JSON content of ~/.claude/settings.json.
func (a *App) GetClaudeSettings() string { return agent.ReadClaudeSettings() }

// SaveClaudeSettings validates and writes ~/.claude/settings.json.
func (a *App) SaveClaudeSettings(content string) error { return agent.WriteClaudeSettings(content) }

// GetClaudeCodeConfig reads model and effortLevel from ~/.claude/settings.json.
func (a *App) GetClaudeCodeConfig() agent.ClaudeCodeConfig { return agent.ReadClaudeCodeConfig() }

// SetClaudeCodeConfig merges model/effortLevel into ~/.claude/settings.json
// ("" removes the key).
func (a *App) SetClaudeCodeConfig(model, effortLevel string) error {
	return agent.WriteClaudeCodeConfig(model, effortLevel)
}

// GetCodexConfig returns the raw TOML content of ~/.codex/config.toml.
func (a *App) GetCodexConfig() string { return agent.ReadCodexConfig() }

// SaveCodexConfig validates and writes ~/.codex/config.toml.
func (a *App) SaveCodexConfig(content string) error { return agent.WriteCodexConfig(content) }

// GetCodexModelConfig reads Codex model, reasoning effort and features.goals.
func (a *App) GetCodexModelConfig() agent.CodexModelConfig { return agent.ReadCodexModelConfig() }

// SetCodexModelConfig merges model, reasoning effort and features.goals into
// ~/.codex/config.toml without touching unrelated settings.
func (a *App) SetCodexModelConfig(model, effortLevel string, goalsEnabled bool) error {
	return agent.WriteCodexModelConfig(model, effortLevel, goalsEnabled)
}

// ─── Presets (stored in Hatch config) ────────────────────────────────────────

// GetClaudeCodePresets returns Claude Code presets, seeding or migrating defaults.
func (a *App) GetClaudeCodePresets() []config.ClaudeCodePreset {
	return a.getAgentPresets(claudePresets, agent.DefaultClaudeCodePresets, agent.MigrateLegacyClaudeCodePresets)
}

// SaveClaudeCodePreset creates or updates a preset (matched by ID).
func (a *App) SaveClaudeCodePreset(preset config.ClaudeCodePreset) error {
	return a.updateAgentPresets(claudePresets, func(list []config.AgentPreset) []config.AgentPreset {
		return upsertAgentPreset(list, preset)
	})
}

// DeleteClaudeCodePreset removes a preset by ID.
func (a *App) DeleteClaudeCodePreset(id string) error {
	return a.updateAgentPresets(claudePresets, func(list []config.AgentPreset) []config.AgentPreset {
		return slices.DeleteFunc(list, func(p config.AgentPreset) bool { return p.ID == id })
	})
}

// GetCodexPresets returns Codex presets, seeding or migrating defaults.
func (a *App) GetCodexPresets() []config.CodexPreset {
	return a.getAgentPresets(codexPresets, agent.DefaultCodexPresets, agent.MigrateLegacyCodexPresets)
}

// SaveCodexPreset creates or updates a preset (matched by ID).
func (a *App) SaveCodexPreset(preset config.CodexPreset) error {
	return a.updateAgentPresets(codexPresets, func(list []config.AgentPreset) []config.AgentPreset {
		return upsertAgentPreset(list, preset)
	})
}

// DeleteCodexPreset removes a preset by ID.
func (a *App) DeleteCodexPreset(id string) error {
	return a.updateAgentPresets(codexPresets, func(list []config.AgentPreset) []config.AgentPreset {
		return slices.DeleteFunc(list, func(p config.AgentPreset) bool { return p.ID == id })
	})
}

// GetAntigravityPresets seeds defaults once, including across restarts.
func (a *App) GetAntigravityPresets() ([]config.AntigravityPreset, error) {
	if err := a.waitConfigReady(); err != nil {
		return nil, err
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	next := a.GetConfig()
	if !next.AntigravityPresetsSeeded && len(next.AntigravityPresets) == 0 {
		next.AntigravityPresets = agent.DefaultAntigravityPresets()
		next.AntigravityPresetsSeeded = true
		if err := a.commitConfig(next); err != nil {
			return nil, err
		}
	}
	result := make([]config.AntigravityPreset, 0, len(next.AntigravityPresets))
	for _, preset := range next.AntigravityPresets {
		result = append(result, preset.Clone())
	}
	return result, nil
}

func (a *App) SaveAntigravityPreset(preset config.AntigravityPreset) error {
	preset.Name, preset.Model = strings.TrimSpace(preset.Name), strings.TrimSpace(preset.Model)
	if err := agent.ValidateAntigravityPreset(preset); err != nil {
		return err
	}
	preset = preset.Clone()
	if preset.ID == "" {
		preset.ID = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return a.updateConfig(func(cfg *config.Config) error {
		if index := slices.IndexFunc(cfg.AntigravityPresets, func(p config.AntigravityPreset) bool { return p.ID == preset.ID }); index >= 0 {
			cfg.AntigravityPresets[index] = preset
		} else {
			cfg.AntigravityPresets = append(cfg.AntigravityPresets, preset)
		}
		cfg.AntigravityPresetsSeeded = true
		return nil
	})
}

func (a *App) DeleteAntigravityPreset(id string) error {
	return a.updateConfig(func(cfg *config.Config) error {
		cfg.AntigravityPresets = slices.DeleteFunc(cfg.AntigravityPresets, func(p config.AntigravityPreset) bool { return p.ID == id })
		cfg.AntigravityPresetsSeeded = true
		return nil
	})
}

func claudePresets(cfg *config.Config) (*[]config.AgentPreset, *bool) {
	return &cfg.ClaudeCodePresets, &cfg.ClaudeCodePresetsSeeded
}

func codexPresets(cfg *config.Config) (*[]config.AgentPreset, *bool) {
	return &cfg.CodexPresets, &cfg.CodexPresetsSeeded
}

func (a *App) getAgentPresets(fields func(*config.Config) (*[]config.AgentPreset, *bool),
	defaults func() []config.AgentPreset, migrate func([]config.AgentPreset) ([]config.AgentPreset, bool),
) []config.AgentPreset {
	if err := a.waitConfigReady(); err != nil {
		return defaults()
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	next := a.GetConfig()
	list, seeded := fields(next)
	previous := *list
	if !*seeded && len(*list) == 0 {
		*list, *seeded = defaults(), true
	} else if migrated, changed := migrate(*list); changed {
		*list = migrated
	} else {
		return append(make([]config.AgentPreset, 0, len(*list)), (*list)...)
	}
	if err := a.commitConfig(next); err != nil {
		return append(make([]config.AgentPreset, 0, len(previous)), previous...)
	}
	return slices.Clone(*list)
}

func (a *App) updateAgentPresets(fields func(*config.Config) (*[]config.AgentPreset, *bool), edit func([]config.AgentPreset) []config.AgentPreset) error {
	return a.updateConfig(func(cfg *config.Config) error {
		list, seeded := fields(cfg)
		*list, *seeded = edit(*list), true
		return nil
	})
}

func upsertAgentPreset(list []config.AgentPreset, preset config.AgentPreset) []config.AgentPreset {
	if preset.ID == "" {
		preset.ID = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	for i, current := range list {
		if current.ID == preset.ID {
			list[i] = preset
			return list
		}
	}
	return append(list, preset)
}
