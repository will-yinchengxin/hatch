package app

import (
	"os"
	"path/filepath"
	"testing"

	"hatch/ai/agent"
	"hatch/core/config"
)

func TestAntigravityPresetLifecycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := &App{cfg: config.Default()}

	presets, err := a.GetAntigravityPresets()
	if err != nil || len(presets) != 4 || presets[0].Model != "Gemini 4 Hydrogen (Low)" {
		t.Fatalf("default presets: %+v, %v", presets, err)
	}
	disabled := false
	for _, preset := range presets {
		if err := a.DeleteAntigravityPreset(preset.ID); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	a.cfg = saved
	presets, err = a.GetAntigravityPresets()
	if err != nil || len(presets) != 0 {
		t.Fatalf("deleted defaults returned: %+v, %v", presets, err)
	}
	preset := config.AntigravityPreset{Name: " Focus ", Model: " Custom ", AgentMode: "plan", EnableTerminalSandbox: &disabled}
	if err := a.SaveAntigravityPreset(preset); err != nil {
		t.Fatal(err)
	}
	disabled = true
	presets, err = a.GetAntigravityPresets()
	if err != nil || len(presets) != 1 || presets[0].ID == "" || presets[0].Name != "Focus" ||
		presets[0].Model != "Custom" || presets[0].EnableTerminalSandbox == nil || *presets[0].EnableTerminalSandbox {
		t.Fatalf("saved preset: %+v, %v", presets, err)
	}
	preset = presets[0]
	*preset.EnableTerminalSandbox = true
	if *a.cfg.AntigravityPresets[0].EnableTerminalSandbox {
		t.Fatal("getter exposed persisted state")
	}
	preset.Name = "Review"
	if err := a.SaveAntigravityPreset(preset); err != nil {
		t.Fatal(err)
	}
	saved, err = config.Load()
	if err != nil || len(saved.AntigravityPresets) != 1 || saved.AntigravityPresets[0].Name != "Review" ||
		!*saved.AntigravityPresets[0].EnableTerminalSandbox {
		t.Fatalf("edited preset: %+v, %v", saved, err)
	}
	preset.AgentMode = "unknown"
	if err := a.SaveAntigravityPreset(preset); err == nil {
		t.Fatal("accepted unsupported mode")
	}
}

func TestAntigravityPresetSaveFailureRestoresMemory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "Library"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "Hatch"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: config.Default()}
	if _, err := a.GetAntigravityPresets(); err == nil {
		t.Fatal("expected seed write to fail")
	}
	if a.cfg.AntigravityPresetsSeeded || len(a.cfg.AntigravityPresets) != 0 {
		t.Fatal("failed seed changed in-memory state")
	}
}

func TestAntigravitySettingsBindings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &App{}
	initial, err := a.GetAntigravityConfig()
	if err != nil {
		t.Fatal(err)
	}
	saved, err := a.SaveAntigravityConfig(`{"trustedWorkspaces":["/one"],"notifications":true}`, initial.Revision)
	if err != nil {
		t.Fatal(err)
	}
	model := "Gemini 4 Carbon (High)"
	updated, err := a.UpdateAntigravitySettings(agent.AntigravitySettingsPatch{Model: &model}, saved.Revision)
	if err != nil || updated.Model != model || !updated.Notifications {
		t.Fatalf("updated: %+v, %v", updated, err)
	}
	if _, err := a.RemoveAntigravityTrustedWorkspace("/one", saved.Revision); err == nil {
		t.Fatal("stale revision accepted")
	}
	next, err := a.RemoveAntigravityTrustedWorkspace("/one", updated.Revision)
	if err != nil || len(next.TrustedWorkspaces) != 0 {
		t.Fatalf("trust removal: %+v, %v", next, err)
	}
}
func TestSaveCodexConfigRejectsInvalidTOML(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	if err := a.SaveCodexConfig("model = ["); err == nil {
		t.Fatal("expected invalid TOML to be rejected")
	}
}
