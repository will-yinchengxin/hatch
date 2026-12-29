package app

import (
	"errors"
	"maps"
	"slices"
	"strings"

	"hatch/ai/prompts"
	"hatch/core/config"
)

// ─── AI · 连接（OpenAI 兼容 provider）与提示词 ───────────────────────────────

// AIProvidersResult is the provider list plus the active one.
type AIProvidersResult struct {
	AIEnabled        bool                `json:"aiEnabled"`
	Providers        []config.AIProvider `json:"providers"`
	ActiveProviderID string              `json:"activeProviderId"`
}

// SaveAIConfig persists OpenAI-compatible model settings.
func (a *App) SaveAIConfig(ai config.AIConfig) error {
	return a.updateConfig(func(cfg *config.Config) error {
		ai.UserSetEnabled = true
		cfg.AI = ai
		return nil
	})
}

// SetAIEnabled changes only the switch, preserving concurrent settings edits.
func (a *App) SetAIEnabled(enabled bool) error {
	return a.updateConfig(func(cfg *config.Config) error {
		cfg.AI.Enabled = enabled
		cfg.AI.UserSetEnabled = true
		return nil
	})
}

// Editing trace retention is independent of the user's AI switch.
func (a *App) SaveAITraceRetainDays(days int) error {
	if days < 1 {
		return errors.New("保留天数必须大于零")
	}
	return a.updateConfig(func(cfg *config.Config) error {
		cfg.AI.TraceRetainDays = days
		return nil
	})
}

func (a *App) GetAIProviders() AIProvidersResult {
	a.waitReady()
	a.mu.RLock()
	defer a.mu.RUnlock()
	providers := make([]config.AIProvider, len(a.cfg.AIProviders))
	copy(providers, a.cfg.AIProviders)
	return AIProvidersResult{AIEnabled: a.cfg.AI.Enabled, Providers: providers, ActiveProviderID: a.cfg.ActiveProviderID}
}

// SaveAIProviders replaces the provider list and mirrors the active provider
// into the legacy cfg.AI fields.
func (a *App) SaveAIProviders(providers []config.AIProvider, activeID string) error {
	return a.updateConfig(func(cfg *config.Config) error {
		canAutoEnable := !cfg.AI.UserSetEnabled && !cfg.AI.Enabled && !cfg.HasCompleteAI()
		cfg.AIProviders = slices.Clone(providers)
		cfg.ActiveProviderID = activeID
		if len(providers) == 0 {
			cfg.ActiveProviderID = ""
			cfg.AI.BaseURL, cfg.AI.APIKey, cfg.AI.Model = "", "", ""
			cfg.AI.Enabled = false
			return nil
		}
		for _, p := range providers {
			if p.ID == activeID {
				if canAutoEnable && p.Complete() {
					cfg.AI.Enabled = true
				}
				cfg.AI.BaseURL = p.BaseURL
				cfg.AI.APIKey = p.APIKey
				cfg.AI.Model = p.Model
				break
			}
		}
		return nil
	})
}

// TestAIConfig sends a tiny request to the given OpenAI-compatible API.
func (a *App) TestAIConfig(ai config.AIConfig) (string, error) {
	ai.Enabled = true
	return a.callAIOp(prompts.OpTestAIConfig, ai, prompts.TestAIConfig, "ping")
}

// GeneratePrompt turns a description into a draft without applying it to any template.
func (a *App) GeneratePrompt(description string) (string, error) {
	description = strings.TrimSpace(description)
	if description == "" {
		return "", errors.New("请先描述要实现的功能")
	}
	ai, err := a.readyAI()
	if err != nil {
		return "", err
	}
	result, err := a.callAIOp(prompts.OpGeneratePrompt, ai, prompts.GeneratePrompt, description)
	if err != nil {
		return "", err
	}
	result = strings.TrimSpace(result)
	if result == "" {
		return "", errors.New("模型没有返回提示词，请重试")
	}
	return result, nil
}

// GetPromptTemplates returns the user's prompt overrides (op → system prompt).
func (a *App) GetPromptTemplates() map[string]string {
	a.waitReady()
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make(map[string]string, len(a.cfg.PromptTemplates))
	for k, v := range a.cfg.PromptTemplates {
		out[k] = v
	}
	return out
}

// GetDefaultPrompts returns the built-in system prompts so the UI can show
// exactly what an override replaces.
func (a *App) GetDefaultPrompts() map[string]string {
	return prompts.Defaults()
}

// SavePromptTemplates replaces the prompt overrides map.
func (a *App) SavePromptTemplates(tpl map[string]string) error {
	return a.updateConfig(func(cfg *config.Config) error {
		cfg.PromptTemplates = maps.Clone(tpl)
		return nil
	})
}
