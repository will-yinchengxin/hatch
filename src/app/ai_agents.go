package app

import (
	"context"
	"slices"
	"strconv"
	"strings"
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

func (a *App) UpdateAntigravitySettings(patch agent.AntigravitySettingsPatch, revision string) (agent.AntigravityConfig, error) {
	return agent.UpdateAntigravitySettings(patch, revision)
}

func (a *App) RemoveAntigravityTrustedWorkspace(path, revision string) (agent.AntigravityConfig, error) {
	return agent.RemoveAntigravityTrustedWorkspace(path, revision)
}

func (a *App) AntigravityRemoteControl(action string) (agent.AntigravityRemoteStatus, error) {
	return agent.AntigravityRemoteControl(a.ctx, action)
}

func (a *App) UpdateAntigravityCLI() (string, error) {
	return agent.UpdateAntigravityCLI(a.ctx)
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

// GetAntigravityPresets seeds defaults once, including across restarts.
func (a *App) GetAntigravityPresets() ([]config.AntigravityPreset, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.cfg.AntigravityPresetsSeeded && len(a.cfg.AntigravityPresets) == 0 {
		if err := a.persistAntigravityPresets(agent.DefaultAntigravityPresets()); err != nil {
			return nil, err
		}
	}
	result := make([]config.AntigravityPreset, 0, len(a.cfg.AntigravityPresets))
	for _, preset := range a.cfg.AntigravityPresets {
		result = append(result, preset.Clone())
	}
	return result, nil
}

func (a *App) SaveAntigravityPreset(preset config.AntigravityPreset) error {
	preset.Name, preset.Model = strings.TrimSpace(preset.Name), strings.TrimSpace(preset.Model)
	if err := agent.ValidateAntigravityPreset(preset); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	preset = preset.Clone()
	if preset.ID == "" {
		preset.ID = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	next := slices.Clone(a.cfg.AntigravityPresets)
	if index := slices.IndexFunc(next, func(p config.AntigravityPreset) bool { return p.ID == preset.ID }); index >= 0 {
		next[index] = preset
	} else {
		next = append(next, preset)
	}
	return a.persistAntigravityPresets(next)
}

func (a *App) DeleteAntigravityPreset(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	next := slices.DeleteFunc(slices.Clone(a.cfg.AntigravityPresets), func(p config.AntigravityPreset) bool {
		return p.ID == id
	})
	return a.persistAntigravityPresets(next)
}

func (a *App) persistAntigravityPresets(next []config.AntigravityPreset) error {
	return persistAgentPresets(a, &a.cfg.AntigravityPresets, &a.cfg.AntigravityPresetsSeeded, next, true)
}

// The preset helpers are called with a.mu held.
func (a *App) getAgentPresets(list *[]config.AgentPreset, seeded *bool,
	defaults func() []config.AgentPreset, migrate func([]config.AgentPreset) ([]config.AgentPreset, bool),
) []config.AgentPreset {
	if !*seeded && len(*list) == 0 {
		_ = persistAgentPresets(a, list, seeded, defaults(), true)
	} else if migrated, changed := migrate(*list); changed {
		_ = persistAgentPresets(a, list, seeded, migrated, *seeded)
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
			return persistAgentPresets(a, list, seeded, next, true)
		}
	}
	return persistAgentPresets(a, list, seeded, append(next, preset), true)
}

func (a *App) deleteAgentPreset(list *[]config.AgentPreset, seeded *bool, id string) error {
	next := slices.DeleteFunc(slices.Clone(*list), func(preset config.AgentPreset) bool {
		return preset.ID == id
	})
	return persistAgentPresets(a, list, seeded, next, true)
}

func persistAgentPresets[T any](a *App, list *[]T, seeded *bool, next []T, nextSeeded bool) error {
	previous, wasSeeded := *list, *seeded
	*list, *seeded = next, nextSeeded
	if err := a.cfg.Save(); err != nil {
		*list, *seeded = previous, wasSeeded
		return err
	}
	return nil
}
