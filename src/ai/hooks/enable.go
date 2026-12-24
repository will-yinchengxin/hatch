package hooks

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"hatch/ai/agent"
	"hatch/core/config"
)

var ErrConflict = errors.New("配置中已存在匹配的手写钩子")

// EnableResult is the registry to persist after the target accepts the change.
type EnableResult struct {
	Hooks []config.HookDef
}

// SetEnabled applies one target toggle and returns the updated registry. The
// caller serializes edits to the registry and its target files.
func SetEnabled(registry []config.HookDef, id, target string, enabled bool) (EnableResult, error) {
	if !ValidID(id) {
		return EnableResult{}, fmt.Errorf("invalid hook id")
	}
	if target != TargetClaude && target != TargetCodex {
		return EnableResult{}, fmt.Errorf("unknown hook target: %s", target)
	}
	index := slices.IndexFunc(registry, func(h config.HookDef) bool { return h.ID == id })
	if index < 0 {
		return EnableResult{}, fmt.Errorf("hook not found: %s", id)
	}
	hook := registry[index]
	label, path := "Codex", "~/.codex/hooks.json"
	wasEnabled, conflict := hook.EnabledInCodex, CodexEntryExists
	if target == TargetClaude {
		label, path = "Claude Code", "~/.claude/settings.json"
		wasEnabled, conflict = hook.EnabledInClaude, ClaudeEntryExists
	}
	if enabled && !SupportedBy(hook.Event, target) {
		return EnableResult{}, fmt.Errorf("事件「%s」不被 %s 支持", hook.Event, label)
	}
	if enabled && !wasEnabled {
		exists, err := conflict(hook)
		if err != nil {
			return EnableResult{}, err
		}
		if exists {
			return EnableResult{}, fmt.Errorf("%s %w，已跳过以避免覆盖；如需 Hatch 接管请先在 %s 中删除该条目", label, ErrConflict, path)
		}
	}

	next := Clone(registry)
	var err error
	if target == TargetClaude {
		next[index].EnabledInClaude = enabled
		err = WriteClaude(hook, enabled)
	} else {
		next[index].EnabledInCodex = enabled
		err = WriteCodex(next)
	}
	if err != nil {
		return EnableResult{}, err
	}
	next[index].UpdatedAt = time.Now().Unix()
	return EnableResult{Hooks: next}, nil
}

func TargetPath(target string) (string, error) {
	switch target {
	case TargetClaude:
		return agent.ClaudeSettingsPath()
	case TargetCodex:
		return agent.CodexHooksPath()
	}
	return "", fmt.Errorf("unknown hook target: %s", target)
}

// Remove only this ID, even if a previous sync left registry flags stale.
func RemoveFrom(path, id string) error {
	if !ValidID(id) {
		return fmt.Errorf("invalid hook id")
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return rewriteHooksFile(path, path, func(obj map[string]interface{}) { removeHatchHandler(obj, id) })
}
