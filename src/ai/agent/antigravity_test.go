package agent

import (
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
	if err != nil || saved != model {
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
