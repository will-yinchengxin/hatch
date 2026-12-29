package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"

	"hatch/ai/hooks"
	"hatch/ai/prompts"
	"hatch/core/config"
)

// ─── AI · Hooks ──────────────────────────────────────────────────────────────
//
// The registry lives in config.Hooks; hatch/ai/hooks renders and syncs it
// into ~/.claude/settings.json and ~/.codex/hooks.json.

// GetHookEventSupport returns the event catalog for the UI dropdown and toggle gating.
func (a *App) GetHookEventSupport() []hooks.EventInfo {
	return hooks.Events()
}

// GetHookTemplates returns the built-in starter hooks gallery.
func (a *App) GetHookTemplates() []config.HookDef {
	return hooks.Templates()
}

// ListHooks returns the hook registry, newest first. On first call it seeds the
// default "hello" test hook and enables it for Claude Code (unless a
// hand-written hook would conflict), so the capability works out of the box.
func (a *App) ListHooks() ([]config.HookDef, error) {
	if err := a.waitReady(); err != nil {
		return nil, err
	}
	a.hookOpMu.Lock()
	defer a.hookOpMu.Unlock()
	a.mu.RLock()
	seeded := a.cfg.HooksSeeded
	a.mu.RUnlock()
	if !seeded {
		err := a.updateExternal(func(cfg *config.Config, tx *externalEdit) error {
			def := hooks.DefaultHello()
			cfg.Hooks = append(cfg.Hooks, def)
			cfg.HooksSeeded = true
			err := tx.toggleHook(cfg, def.ID, hooks.TargetClaude, true)
			if errors.Is(err, hooks.ErrConflict) {
				return nil
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	a.mu.RLock()
	out := hooks.Clone(a.cfg.Hooks)
	a.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt == out[j].UpdatedAt {
			return out[i].ID < out[j].ID
		}
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out, nil
}

// GetHooksStats returns the sidenav counts.
func (a *App) GetHooksStats() hooks.Stats {
	a.waitReady()
	a.mu.RLock()
	defer a.mu.RUnlock()
	return hooks.CountStats(a.cfg.Hooks)
}

// SaveHook creates or updates a hook (matched by ID), preserving sync flags.
// It does not write any target file; the frontend re-syncs enabled targets after save.
func (a *App) SaveHook(hook config.HookDef) error {
	a.hookOpMu.Lock()
	defer a.hookOpMu.Unlock()
	hook, err := hooks.Normalize(hook)
	if err != nil {
		return err
	}
	return a.updateConfig(func(cfg *config.Config) error {
		for i, h := range cfg.Hooks {
			if h.ID == hook.ID {
				hook.EnabledInClaude = h.EnabledInClaude
				hook.EnabledInCodex = h.EnabledInCodex
				cfg.Hooks[i] = hook
				return nil
			}
		}
		cfg.Hooks = append(cfg.Hooks, hook)
		return nil
	})
}

// DeleteHook removes a hook from the registry and from any target it was synced to.
func (a *App) DeleteHook(id string) error {
	a.hookOpMu.Lock()
	defer a.hookOpMu.Unlock()
	if !hooks.ValidID(id) {
		return fmt.Errorf("invalid hook id")
	}
	return a.updateExternal(func(cfg *config.Config, tx *externalEdit) error {
		if _, ok := hooks.Find(cfg.Hooks, id); !ok {
			return nil
		}
		for _, target := range []string{hooks.TargetClaude, hooks.TargetCodex} {
			path, err := hooks.TargetPath(target)
			if err != nil {
				return err
			}
			if err := tx.change(path, func() error { return hooks.RemoveFrom(path, id) }); err != nil {
				return err
			}
		}
		cfg.Hooks = slices.DeleteFunc(cfg.Hooks, func(h config.HookDef) bool { return h.ID == id })
		return nil
	})
}

// SetHookEnabled syncs (or removes) one hook to/from target ("claude" | "codex").
// First-time enable refuses to clobber a matching hand-written hook; the
// config flag is only committed after the target file was written.
func (a *App) SetHookEnabled(id, target string, enabled bool) error {
	a.hookOpMu.Lock()
	defer a.hookOpMu.Unlock()
	return a.updateExternal(func(cfg *config.Config, tx *externalEdit) error { return tx.toggleHook(cfg, id, target, enabled) })
}

func (tx *externalEdit) toggleHook(cfg *config.Config, id, target string, enabled bool) error {
	path, err := hooks.TargetPath(target)
	if err != nil {
		return err
	}
	return tx.change(path, func() error {
		result, err := hooks.SetEnabled(cfg.Hooks, id, target, enabled)
		if err != nil {
			return err
		}
		cfg.Hooks = result.Hooks
		return nil
	})
}

// SuggestHookFromDescription asks the configured AI to draft a command hook
// from a natural-language description. The draft is never persisted here.
func (a *App) SuggestHookFromDescription(description string) (config.HookDef, error) {
	ai, err := a.readyAI()
	if err != nil {
		return config.HookDef{}, err
	}
	userBytes, _ := json.Marshal(map[string]any{"description": description})
	raw, err := a.callAIOp(prompts.OpSuggestHookFromDescription, ai, prompts.HookDraft(), string(userBytes))
	if err != nil {
		return config.HookDef{}, err
	}
	return hooks.ParseDraft(raw)
}

// SuggestHookEdit asks the configured AI to refine an existing hook given an
// instruction. The improved draft keeps current.ID and is never persisted here.
func (a *App) SuggestHookEdit(current config.HookDef, instruction string) (config.HookDef, error) {
	ai, err := a.readyAI()
	if err != nil {
		return config.HookDef{}, err
	}
	userBytes, _ := json.Marshal(map[string]any{
		"current":     current,
		"instruction": instruction,
	})
	raw, err := a.callAIOp(prompts.OpSuggestHookEdit, ai, prompts.HookEdit(), string(userBytes))
	if err != nil {
		return config.HookDef{}, err
	}
	draft, err := hooks.ParseDraft(raw)
	if err != nil {
		return config.HookDef{}, err
	}
	if current.ID != "" {
		draft.ID = current.ID
	}
	return draft, nil
}
