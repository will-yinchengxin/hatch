package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hatch/core/config"
)

func TestSetEnabledTargetLifecycle(t *testing.T) {
	for target, relative := range map[string]string{TargetClaude: ".claude/settings.json", TargetCodex: ".codex/hooks.json"} {
		t.Run(target, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			path := filepath.Join(home, relative)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			const manual = `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"manual"}]}]}}`
			if err := os.WriteFile(path, []byte(manual), 0o600); err != nil {
				t.Fatal(err)
			}
			registry := []config.HookDef{{ID: "fixture", Event: "Stop", Command: "manual"}}
			if _, err := SetEnabled(registry, "fixture", target, true); err == nil || !strings.Contains(err.Error(), "手写钩子") {
				t.Fatalf("hand-written conflict: %v", err)
			}
			if got, _ := os.ReadFile(path); string(got) != manual {
				t.Fatal("conflicting file was modified")
			}
			registry[0].Command = "managed"
			result, err := SetEnabled(registry, "fixture", target, true)
			if err != nil {
				t.Fatal(err)
			}
			hook := result.Hooks[0]
			if hook.EnabledInClaude != (target == TargetClaude) || hook.EnabledInCodex != (target == TargetCodex) || hook.UpdatedAt == 0 || registry[0].UpdatedAt != 0 {
				t.Fatalf("incorrect result or changed input: %+v, %+v", hook, registry[0])
			}
			if got, err := os.ReadFile(path); err != nil || !strings.Contains(string(got), `"hatchId": "fixture"`) {
				t.Fatalf("missing ownership marker: %s, %v", got, err)
			}
			result, err = SetEnabled(result.Hooks, "fixture", target, false)
			if err != nil || result.Hooks[0].EnabledInClaude || result.Hooks[0].EnabledInCodex {
				t.Fatalf("disable: %+v, %v", result, err)
			}
			if got, err := os.ReadFile(path); err != nil || strings.Contains(string(got), "hatchId") || !strings.Contains(string(got), "manual") {
				t.Fatalf("disable removed a hand-written hook: %s, %v", got, err)
			}
		})
	}
}

func TestSetEnabledGatesCodexUnsupportedEvents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	registry := []config.HookDef{{ID: "fixture", Event: "Notification", Command: "managed"}}
	if _, err := SetEnabled(registry, "fixture", TargetCodex, true); err == nil || !strings.Contains(err.Error(), "不被 Codex 支持") {
		t.Fatalf("unsupported event: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "hooks.json")); !os.IsNotExist(err) {
		t.Fatalf("unsupported hook wrote target: %v", err)
	}
}
