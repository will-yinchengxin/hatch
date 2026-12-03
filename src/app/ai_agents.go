package app

import (
	"context"
	"slices"
	"strconv"
	"time"

	"hatch/ai/agent"
	"hatch/core/config"
)

// ─── AI · 助手（Claude Code / Codex / Antigravity） ───────────────────────

// GetClaudeCodeStatus reports claude CLI install/version, VPN tunnel state and
// cached rate-limit usage.
func (a *App) GetClaudeCodeStatus() agent.ClaudeCodeStatus { return agent.ClaudeStatus() }

// RefreshClaudeUsage sends a one-line Haiku prompt through the claude CLI to
// pull fresh 5h/7d rate limits into the statusline cache, then returns the
// updated status.
func (a *App) RefreshClaudeUsage() (agent.ClaudeCodeStatus, error) {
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
	return agent.FetchAntigravityUsage(a.ctx)
}

// InstallAssistantCLI installs a missing assistant CLI and verifies its version.
func (a *App) InstallAssistantCLI(name string) (string, error) {
	return agent.InstallAssistantCLI(a.ctx, name)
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

func (a *App) ListAntigravityModels() ([]string, error) {
	return agent.ListAntigravityModels(a.ctx)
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
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.getAgentPresets(&a.cfg.ClaudeCodePresets, &a.cfg.ClaudeCodePresetsSeeded,
		agent.DefaultClaudeCodePresets, agent.MigrateLegacyClaudeCodePresets)
}

// SaveClaudeCodePreset creates or updates a preset (matched by ID).
func (a *App) SaveClaudeCodePreset(preset config.ClaudeCodePreset) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.saveAgentPreset(&a.cfg.ClaudeCodePresets, &a.cfg.ClaudeCodePresetsSeeded, preset)
}

// DeleteClaudeCodePreset removes a preset by ID.
func (a *App) DeleteClaudeCodePreset(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.deleteAgentPreset(&a.cfg.ClaudeCodePresets, &a.cfg.ClaudeCodePresetsSeeded, id)
}

// GetCodexPresets returns Codex presets, seeding or migrating defaults.
func (a *App) GetCodexPresets() []config.CodexPreset {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.getAgentPresets(&a.cfg.CodexPresets, &a.cfg.CodexPresetsSeeded,
		agent.DefaultCodexPresets, agent.MigrateLegacyCodexPresets)
}

// SaveCodexPreset creates or updates a preset (matched by ID).
func (a *App) SaveCodexPreset(preset config.CodexPreset) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.saveAgentPreset(&a.cfg.CodexPresets, &a.cfg.CodexPresetsSeeded, preset)
}

// DeleteCodexPreset removes a preset by ID.
func (a *App) DeleteCodexPreset(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.deleteAgentPreset(&a.cfg.CodexPresets, &a.cfg.CodexPresetsSeeded, id)
}

// The preset helpers are called with a.mu held.
func (a *App) getAgentPresets(list *[]config.AgentPreset, seeded *bool,
	defaults func() []config.AgentPreset, migrate func([]config.AgentPreset) ([]config.AgentPreset, bool),
) []config.AgentPreset {
	if !*seeded && len(*list) == 0 {
		_ = a.persistAgentPresets(list, seeded, defaults(), true)
	} else if migrated, changed := migrate(*list); changed {
		_ = a.persistAgentPresets(list, seeded, migrated, *seeded)
	}
	return append(make([]config.AgentPreset, 0, len(*list)), (*list)...)
}

func (a *App) saveAgentPreset(list *[]config.AgentPreset, seeded *bool, preset config.AgentPreset) error {
	if preset.ID == "" {
		preset.ID = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	next := slices.Clone(*list)
	for i, current := range next {
		if current.ID == preset.ID {
			next[i] = preset
			return a.persistAgentPresets(list, seeded, next, true)
		}
	}
	return a.persistAgentPresets(list, seeded, append(next, preset), true)
}

func (a *App) deleteAgentPreset(list *[]config.AgentPreset, seeded *bool, id string) error {
	next := slices.DeleteFunc(slices.Clone(*list), func(preset config.AgentPreset) bool {
		return preset.ID == id
	})
	return a.persistAgentPresets(list, seeded, next, true)
}

func (a *App) persistAgentPresets(list *[]config.AgentPreset, seeded *bool, next []config.AgentPreset, nextSeeded bool) error {
	previous, wasSeeded := *list, *seeded
	*list, *seeded = next, nextSeeded
	if err := a.cfg.Save(); err != nil {
		*list, *seeded = previous, wasSeeded
		return err
	}
	return nil
}
