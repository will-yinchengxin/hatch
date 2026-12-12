package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAntigravityConfigEdits(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg, err := ReadAntigravityConfig()
	if err != nil || cfg.Content != "{}\n" || !cfg.Valid {
		t.Fatalf("missing config: %+v, %v", cfg, err)
	}

	initial := "{\n  \"notifications\": true, \"futureField\": 9007199254740993\n}\n"
	raw, err := SaveAntigravityConfig(initial, cfg.Revision)
	if err != nil || raw.Content != initial {
		t.Fatalf("save config: %+v, %v", raw, err)
	}
	model, err := SetAntigravityModel("Gemini 4 Neon (High)", raw.Revision)
	if err != nil || model.Model != "Gemini 4 Neon (High)" || !strings.Contains(model.Content, "9007199254740993") {
		t.Fatalf("save model: %+v, %v", model, err)
	}
	path := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	backups, _ := filepath.Glob(path + ".hatch-backup-*")
	if len(backups) != 1 {
		t.Fatalf("expected one backup, got %v", backups)
	}
	old, err := os.ReadFile(backups[0])
	if err != nil || string(old) != initial {
		t.Fatalf("backup: %s, %v", old, err)
	}
	if _, err := SaveAntigravityConfig("{}", raw.Revision); err == nil {
		t.Fatal("stale write succeeded")
	}
	for _, invalid := range []string{"[]", "null", "{", `{"model": 3}`, `{"model":null}`} {
		if _, err := SaveAntigravityConfig(invalid, model.Revision); err == nil {
			t.Fatalf("invalid config %q was accepted", invalid)
		}
	}
	saved, err := ReadAntigravityConfig()
	if err != nil || !reflect.DeepEqual(saved, model) {
		t.Fatalf("invalid edit changed settings: %+v, %v", saved, err)
	}
	reset, err := SetAntigravityModel("", saved.Revision)
	if err != nil || reset.Model != "" || strings.Contains(reset.Content, `"model"`) {
		t.Fatalf("reset default: %+v, %v", reset, err)
	}
}

func TestParseAntigravityModelLabels(t *testing.T) {
	output := "Fetching available models...\n  gemini-4-neon-high           Gemini 4 Neon (High)\n"
	output += "gemini-4-hydrogen-medium\tGemini 4 Hydrogen (Medium)\n"
	output += "gemini-4-neon-high        Gemini 4 Neon (High)\nError: Please sign in.\n"
	want := []string{"Gemini 4 Neon (High)", "Gemini 4 Hydrogen (Medium)"}
	if got := parseAntigravityModelLabels(output); !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %v, want %v", got, want)
	}
}

func TestUpdateAntigravitySettingsAndRemoveTrust(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initial, err := SaveAntigravityConfig(`{"$schema":"example","permissions":{"deny":["a"]},"trustedWorkspaces":["/a","/b"],"enableTerminalSandbox":true,"verbosity":"high"}`, "missing")
	if err != nil {
		t.Fatal(err)
	}
	off := false
	mode := "plan"
	next, err := UpdateAntigravitySettings(AntigravitySettingsPatch{AgentMode: &mode, EnableTerminalSandbox: &off}, initial.Revision)
	if err != nil || next.AgentMode != mode || next.EnableTerminalSandbox || next.Verbosity != "high" ||
		!strings.Contains(next.Content, `"permissions"`) || !strings.Contains(next.Content, `"$schema"`) {
		t.Fatalf("structured update: %+v, %v", next, err)
	}
	invalid := "invalid"
	if _, err := UpdateAntigravitySettings(AntigravitySettingsPatch{AgentMode: &invalid}, next.Revision); err == nil {
		t.Fatal("invalid execution mode accepted")
	}
	if _, err := SaveAntigravityConfig(`{"useG1Credits":null}`, next.Revision); err == nil {
		t.Fatal("null boolean accepted")
	}
	if _, err := SaveAntigravityConfig(`{"trustedWorkspaces":["/a",null]}`, next.Revision); err == nil {
		t.Fatal("null trust path accepted")
	}
	if _, err := RemoveAntigravityTrustedWorkspace("/a", initial.Revision); err == nil {
		t.Fatal("stale removal succeeded")
	}
	removed, err := RemoveAntigravityTrustedWorkspace("/a", next.Revision)
	if err != nil || !reflect.DeepEqual(removed.TrustedWorkspaces, []string{"/b"}) {
		t.Fatalf("remove trust: %+v, %v", removed, err)
	}
}

func TestUpdateAntigravitySettingsResetsDefaults(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initial, err := SaveAntigravityConfig(`{"toolPermission":"request-review","agentMode":"plan","futureField":9007199254740993}`, "missing")
	if err != nil {
		t.Fatal(err)
	}

	empty := ""
	permissionReset, err := UpdateAntigravitySettings(AntigravitySettingsPatch{ToolPermission: &empty}, initial.Revision)
	if err != nil || permissionReset.AgentMode != "plan" {
		t.Fatalf("reset tool permission: %+v, %v", permissionReset, err)
	}
	reset, err := UpdateAntigravitySettings(AntigravitySettingsPatch{AgentMode: &empty}, permissionReset.Revision)
	if err != nil {
		t.Fatal(err)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(reset.Content), &fields); err != nil {
		t.Fatal(err)
	}
	want := map[string]json.RawMessage{"futureField": json.RawMessage("9007199254740993")}
	if !reflect.DeepEqual(fields, want) {
		t.Fatalf("expected only the unchanged unknown field, got %s", reset.Content)
	}
}

func TestAntigravityRemoteStatusParsing(t *testing.T) {
	for input, want := range map[string]string{
		"Daemon status: not running\nInstance name: not assigned yet": "stopped",
		"Daemon status: running (PID 123)\r\nInstance name: local":    "running",
		"Instance name: running":                                      "unavailable",
		"Daemon status: not running correctly":                        "unavailable",
	} {
		if got := parseAntigravityRemoteStatus(input); got != want {
			t.Errorf("parse %q = %q, want %q", input, got, want)
		}
	}
}

func TestAntigravityOperationsUseFixedCLICommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("AGY_FIXTURE_STATE", filepath.Join(dir, "state"))
	script := `#!/bin/sh
case "$*" in
    'remote-control start') printf running > "$AGY_FIXTURE_STATE" ;;
    'remote-control stop') printf 'not running' > "$AGY_FIXTURE_STATE" ;;
    'remote-control status')
        IFS= read -r state < "$AGY_FIXTURE_STATE"
        printf 'Daemon status: %s\n' "$state"
        ;;
    'update') printf 'Already up to date\n' ;;
    *) exit 13 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "agy"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	for _, action := range []struct{ command, state string }{{"start", "running"}, {"stop", "stopped"}} {
		status, err := AntigravityRemoteControl(ctx, action.command)
		if err != nil || status.State != action.state {
			t.Errorf("%s returned %+v, %v", action.command, status, err)
		}
	}
	if _, err := AntigravityRemoteControl(ctx, "--help"); err == nil {
		t.Error("unexpected daemon action accepted")
	}
	if output, err := UpdateAntigravityCLI(ctx); err != nil || output != "Already up to date" {
		t.Errorf("update returned %q, %v", output, err)
	}
}
