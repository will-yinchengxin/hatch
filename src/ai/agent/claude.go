package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"hatch/core/fsutil"
)

// ClaudeCodeConfig holds the default model and its saved effort.
// EffectiveModel shows the current Anthropic API target for known aliases.
type ClaudeCodeConfig struct {
	Model          string `json:"model"`          // explicit setting in settings.json, "" means default
	EffortLevel    string `json:"effortLevel"`    // explicit setting in settings.json
	EffectiveModel string `json:"effectiveModel"` // Model with aliases resolved, "" when unset
}

// claudeModelAliases maps the aliases accepted by `claude --model` to the concrete
// model each one currently resolves to. Keep in sync with claudeModels in main.js.
// (Anthropic API targets as of 2026-12; opusplan plans with Opus.)
var claudeModelAliases = map[string]string{
	"opus":     "claude-opus-5-5",
	"sonnet":   "claude-sonnet-5-5",
	"haiku":    "claude-haiku-5-5",
	"fable":    "claude-fable-5-2",
	"best":     "claude-opus-5-5",
	"opusplan": "claude-opus-5-5",
}

// ResolveClaudeModel expands an alias to its concrete model ID; anything else
// (a pinned ID, a custom value, or "") is returned unchanged.
func ResolveClaudeModel(model string) string {
	if concrete, ok := claudeModelAliases[model]; ok {
		return concrete
	}
	return model
}

// ReadClaudeSettings returns the raw JSON of ~/.claude/settings.json ("" if absent).
func ReadClaudeSettings() string {
	path, err := ClaudeSettingsPath()
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// WriteClaudeSettings validates and writes ~/.claude/settings.json.
func WriteClaudeSettings(content string) error {
	if !json.Valid([]byte(content)) {
		return fmt.Errorf("invalid JSON")
	}
	path, err := ClaudeSettingsPath()
	if err != nil {
		return err
	}
	if err := fsutil.BackupIfExists(path); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0644)
}

// ReadClaudeCodeConfig reads the default model and applicable saved effort.
//
// It deliberately does not shell out: `claude` has no subcommand that reports the
// running model, and an unrecognized argument is treated as a prompt — i.e. probing
// would start a real (slow, billed) session on every call.
func ReadClaudeCodeConfig() ClaudeCodeConfig {
	cfg := ClaudeCodeConfig{}
	var raw map[string]interface{}
	if json.Unmarshal([]byte(ReadClaudeSettings()), &raw) != nil {
		return cfg
	}
	cfg.Model, _ = raw["model"].(string)
	cfg.EffectiveModel = ResolveClaudeModel(cfg.Model)
	settings, _ := raw["modelSettings"].(map[string]any)
	modelSettings, _ := settings[cfg.EffectiveModel].(map[string]any)
	cfg.EffortLevel, _ = modelSettings["effortLevel"].(string)
	if cfg.EffortLevel == "" && !claudeRequiresPerModelEffort(cfg.EffectiveModel) {
		cfg.EffortLevel, _ = raw["effortLevel"].(string)
	}
	return cfg
}

func claudeRequiresPerModelEffort(model string) bool {
	switch model {
	case "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-2":
		return true
	}
	return false
}

// WriteClaudeCodeConfig applies the requested model and saved effort.
// Recent Claude versions read effort for new models only from modelSettings.
func WriteClaudeCodeConfig(model, effortLevel string) error {
	if effortLevel == "max" {
		return fmt.Errorf("Claude Code 的 max 仅用于会话，无法保存为默认档位")
	}
	path, err := ClaudeSettingsPath()
	if err != nil {
		return err
	}
	raw := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.UseNumber()
		if !json.Valid(data) || decoder.Decode(&raw) != nil || raw == nil {
			return fmt.Errorf("请先修正 Claude Code 的 settings.json")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if model != "" {
		raw["model"] = model
	} else {
		delete(raw, "model")
	}
	key := ResolveClaudeModel(model)
	modelSettings, _ := raw["modelSettings"].(map[string]any)
	if key != "" && (claudeRequiresPerModelEffort(key) || modelSettings[key] != nil) {
		if raw["modelSettings"] != nil && modelSettings == nil {
			return fmt.Errorf("Claude Code 的 modelSettings 必须是对象")
		}
		if modelSettings == nil {
			modelSettings = map[string]any{}
		}
		models := []string{key}
		if model == "opusplan" {
			models = append(models, ResolveClaudeModel("sonnet"))
		}
		for _, id := range models {
			fields, _ := modelSettings[id].(map[string]any)
			if modelSettings[id] != nil && fields == nil {
				return fmt.Errorf("Claude Code 的 modelSettings[%s] 必须是对象", id)
			}
			if effortLevel != "" {
				if fields == nil {
					fields = map[string]any{}
				}
				fields["effortLevel"] = effortLevel
				modelSettings[id] = fields
			} else {
				delete(fields, "effortLevel")
				if len(fields) == 0 {
					delete(modelSettings, id)
				}
			}
		}
		if len(modelSettings) > 0 {
			raw["modelSettings"] = modelSettings
		} else {
			delete(raw, "modelSettings")
		}
	} else if effortLevel != "" {
		raw["effortLevel"] = effortLevel
	} else {
		delete(raw, "effortLevel")
	}
	out, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteWithBackup(path, out, 0644)
}
