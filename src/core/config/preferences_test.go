package config

import (
	"errors"
	"os"
	"testing"
)

func TestPreferencesNormalized(t *testing.T) {
	for _, tab := range []string{"scripts", "ai", "vpn", "host", "memo"} {
		for _, behavior := range []string{"smart", "hide", "quit"} {
			p := Preferences{DefaultTab: tab, CloseBehavior: behavior, OnboardingDone: true, ShowWatermark: true}
			if p.Normalized() != p {
				t.Errorf("changed valid preferences: %+v", p)
			}
		}
	}
	for _, p := range []Preferences{{}, {DefaultTab: "workbench", CloseBehavior: "exit"}} {
		if got := p.Normalized(); got != (Preferences{DefaultTab: "scripts", CloseBehavior: "smart"}) {
			t.Errorf("unexpected defaults: %+v", got)
		}
	}
}

func TestExplicitModuleSnapshotGuards(t *testing.T) {
	path := writeConfigFile(t, `{"modules":{"memo":false}}`)
	cfg := Default()
	older, err := cfg.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Preferences.DefaultTab = "ai"
	snap, err := cfg.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Preferences.DefaultTab = "vpn"
	const damaged = `{"ai":false}`
	if err := os.WriteFile(path, []byte(damaged), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveModulesSnapshot(snap, Modules{}); err == nil {
		t.Fatal("accepted damaged config")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != damaged {
		t.Fatal("damaged bytes overwritten", err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := SaveModulesSnapshot(snap, Modules{})
	if err != nil || got != (Modules{Workbench: true}) {
		t.Fatalf("fallback: %+v, %v", got, err)
	}
	if _, err := SaveSnapshot(older); !errors.Is(err, ErrSupersededSnapshot) {
		t.Fatal("ordinary save ignored explicit commit", err)
	}
	if _, err := SaveModulesSnapshot(older, DefaultModules()); !errors.Is(err, ErrSupersededSnapshot) {
		t.Fatal("accepted stale module snapshot", err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("config mode", err)
	}
	saved, err := Load()
	if err != nil || saved.Modules != got || saved.Preferences.DefaultTab != "ai" {
		t.Fatal("incorrect snapshot on disk", err)
	}
}
