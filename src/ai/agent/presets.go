package agent

import (
	"errors"
	"hatch/core/config"
)

// DefaultClaudeCodePresets seeds the shortcut list. The first three use aliases so
// they follow the latest model in each family; the top tier pins Fable explicitly.
// Haiku 5.5 supports the effort knob, so the fast tier uses low effort.
func DefaultClaudeCodePresets() []config.ClaudeCodePreset {
	return []config.ClaudeCodePreset{
		{ID: "cc-fast", Name: "极速轻量", Model: "haiku", EffortLevel: "low"},
		{ID: "cc-balanced", Name: "均衡编码", Model: "sonnet", EffortLevel: "medium"},
		{ID: "cc-deep", Name: "复杂分析", Model: "opus", EffortLevel: "high"},
		{ID: "cc-frontier", Name: "深度推理", Model: "claude-fable-5-2", EffortLevel: "xhigh"},
	}
}

// MigrateLegacyClaudeCodePresets refreshes seeded defaults that the user never
// touched. A preset is only replaced when it still matches the old default
// exactly; edited, custom, and deleted presets are left alone.
func MigrateLegacyClaudeCodePresets(presets []config.ClaudeCodePreset) ([]config.ClaudeCodePreset, bool) {
	legacy := []config.ClaudeCodePreset{
		// 4.x generation
		{ID: "cc-fast", Name: "快速响应", Model: "claude-haiku-4-5", EffortLevel: "low"},
		{ID: "cc-balanced", Name: "均衡编码", Model: "claude-sonnet-4-6", EffortLevel: "medium"},
		{ID: "cc-deep", Name: "复杂分析", Model: "claude-sonnet-4-6", EffortLevel: "high"},
		{ID: "cc-frontier", Name: "深度推理", Model: "claude-opus-4-8", EffortLevel: "xhigh"},
		// 5.0 generation
		{ID: "cc-fast", Name: "极速轻量", Model: "haiku", EffortLevel: ""},
		{ID: "cc-frontier", Name: "深度推理", Model: "claude-fable-5", EffortLevel: "xhigh"},
		{ID: "cc-frontier", Name: "深度推理", Model: "claude-fable-5-1", EffortLevel: "xhigh"},
	}
	return migratePresets(presets, legacy, DefaultClaudeCodePresets())
}

// DefaultCodexPresets seeds the Codex shortcut list.
func DefaultCodexPresets() []config.CodexPreset {
	return []config.CodexPreset{
		{ID: "default-fast", Name: "极速轻量", Model: "gpt-6-luna", EffortLevel: "low"},
		{ID: "default-balanced", Name: "均衡编码", Model: "gpt-6.2-sol", EffortLevel: "medium"},
		{ID: "default-deep", Name: "复杂任务", Model: "gpt-6.2-sol", EffortLevel: "high"},
		{ID: "default-frontier", Name: "端到端攻坚", Model: "gpt-6.3-astra", EffortLevel: "xhigh"},
	}
}

// MigrateLegacyCodexPresets is the Codex counterpart of MigrateLegacyClaudeCodePresets.
func MigrateLegacyCodexPresets(presets []config.CodexPreset) ([]config.CodexPreset, bool) {
	legacy := []config.CodexPreset{
		// GPT-5.4 / 5.5 generation
		{ID: "default-fast", Name: "快速日常", Model: "gpt-5.4-mini", EffortLevel: "low"},
		{ID: "default-balanced", Name: "均衡编码", Model: "gpt-5.5", EffortLevel: "medium"},
		{ID: "default-deep", Name: "复杂任务", Model: "gpt-5.5", EffortLevel: "high"},
		{ID: "default-frontier", Name: "最强推理", Model: "gpt-5.5", EffortLevel: "xhigh"},
		// GPT-5.6 generation
		{ID: "default-fast", Name: "极速轻量", Model: "gpt-5.6-luna", EffortLevel: "low"},
		{ID: "default-balanced", Name: "均衡编码", Model: "gpt-5.6-terra", EffortLevel: "medium"},
		{ID: "default-deep", Name: "复杂任务", Model: "gpt-5.6-sol", EffortLevel: "high"},
		{ID: "default-frontier", Name: "多代理攻坚", Model: "gpt-5.6-sol", EffortLevel: "ultra"},
		// Earlier GPT-6 generation
		{ID: "default-balanced", Name: "均衡编码", Model: "gpt-6-sol", EffortLevel: "medium"},
		{ID: "default-deep", Name: "复杂任务", Model: "gpt-6.1-sol", EffortLevel: "high"},
		{ID: "default-frontier", Name: "端到端攻坚", Model: "gpt-6-astra", EffortLevel: "xhigh"},
		{ID: "default-frontier", Name: "端到端攻坚", Model: "gpt-6.2-astra", EffortLevel: "xhigh"},
	}
	return migratePresets(presets, legacy, DefaultCodexPresets())
}

// migratePresets replaces every preset that still equals one of its former
// defaults (any generation) with the current default of the same ID.
func migratePresets(presets, legacy, defaults []config.AgentPreset) ([]config.AgentPreset, bool) {
	current := make(map[string]config.AgentPreset, len(defaults))
	for _, p := range defaults {
		current[p.ID] = p
	}
	out := make([]config.AgentPreset, len(presets))
	copy(out, presets)
	changed := false
	isLegacy := func(p config.AgentPreset) bool {
		for _, old := range legacy {
			if old == p {
				return true
			}
		}
		return false
	}
	for i, p := range out {
		if !isLegacy(p) {
			continue
		}
		out[i] = current[p.ID]
		changed = true
	}
	return out, changed
}

// DefaultAntigravityPresets selects only the model and retains safety settings.
func DefaultAntigravityPresets() []config.AntigravityPreset {
	return []config.AntigravityPreset{
		{ID: "agy-p1", Name: "极速轻量", Model: "Gemini 4 Hydrogen (Low)"},
		{ID: "agy-p2", Name: "均衡编码", Model: "Gemini 4 Hydrogen (Medium)"},
		{ID: "agy-p3", Name: "复杂分析", Model: "Gemini 4 Carbon (High)"},
		{ID: "agy-p4", Name: "端到端攻坚", Model: "Gemini 4 Neon (XHigh)"},
	}
}

func ValidateAntigravityPreset(preset config.AntigravityPreset) error {
	if preset.Name == "" || preset.Model == "" {
		return errors.New("请填写预设名称和模型")
	}
	return (AntigravitySettingsPatch{AgentMode: &preset.AgentMode, ToolPermission: &preset.ToolPermission}).Validate()
}
