package mcp

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hatch/core/config"
)

func TestScanReconcilesParkedProjectsAndLegacy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(home, "z-active")
	empty := filepath.Join(home, "a-empty")
	for _, dir := range []string{project, empty} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const raw = `{"mcpServers":{"Shared":{"command":"fixture","unknown":true}}}`
	claudeFile := filepath.Join(home, ".claude.json")
	if err := os.WriteFile(claudeFile, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".mcp.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	global := Location{Client: ClientClaude, Scope: ScopeUser}.Key()
	parkedLoc := Location{Client: ClientClaude, Scope: ScopeLocal, Project: project}.Key()
	inv := Scan(ScanOptions{
		ExtraProjects: []string{empty, project},
		Meta: []config.MCPMeta{{Name: "Shared", Notes: "kept", Parked: map[string]string{
			global: `{"command":"shadowed"}`, parkedLoc: `{"command":"parked"}`, "invalid-location": `{}`,
		}, LastProbe: map[string]config.MCPProbe{global: {Status: "ok"}}}},
		Legacy: []config.LegacyMCPServer{{ID: "Shared"}, {ID: "legacy", Transport: "stdio", Command: "legacy"}},
	})
	if len(inv.Rows) != 1 || len(inv.Rows[0].Entries) != 3 || !inv.Rows[0].Drift || inv.Rows[0].Meta == nil || inv.Rows[0].Meta.Notes != "kept" {
		t.Fatalf("unexpected rows: %+v", inv.Rows)
	}
	entries := inv.Rows[0].Entries
	if entries[0].Parked || entries[0].Spec.Command != "fixture" || entries[0].Spec.Extra["unknown"] != true || entries[0].Probe == nil || entries[0].Probe.Status != "ok" ||
		!entries[1].Parked || entries[1].Enabled || entries[2].Location.Scope != ScopeProject {
		t.Fatalf("incorrect scope order, metadata or parked reconciliation: %+v", entries)
	}
	if !reflect.DeepEqual(inv.Projects, []ProjectRef{{Path: project, Name: "z-active", HasServers: true}, {Path: empty, Name: "a-empty"}}) || len(inv.Legacy) != 1 || inv.Legacy[0].Name != "legacy" {
		t.Fatalf("projects or legacy: %+v / %+v", inv.Projects, inv.Legacy)
	}
	labels := make([]string, 0, len(inv.Sources))
	for _, source := range inv.Sources {
		labels = append(labels, source.Label)
	}
	if got := strings.Join(labels, "|"); got != "Claude Code (~/.claude.json)|项目 .mcp.json|Codex (~/.codex/config.toml)|Antigravity · 全局|Antigravity · 工作区|Claude Desktop" {
		t.Fatalf("source ordering: %s", got)
	}
	if data, err := os.ReadFile(claudeFile); err != nil || string(data) != raw {
		t.Fatalf("scan rewrote client source: %q, %v", data, err)
	}
}
