package mcp

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hatch/core/config"
)

func TestProjectAOCIComparison(t *testing.T) {
	entry := func(project string) Entry {
		return Entry{Name: "aoci", Location: Location{Client: ClientCodex, Scope: ScopeProject, Project: project},
			Spec: Spec{Transport: TransportStdio, Command: "/bin/aoci", Args: []string{"--repo", project, "mcp"}}}
	}
	a, b := entry("/work/a"), entry("/work/b")
	b.Spec.Extra = map[string]any{"tools": map[string]any{}}
	row := groupRows([]Entry{a, b}, nil)[0]
	if row.Drift || len(row.Entries) != 2 {
		t.Fatal("each AOCI server is bound to its own project")
	}
	for _, e := range row.Entries {
		if e.Spec.Args[1] != e.Location.Project {
			t.Fatal("comparison changed the launch arguments")
		}
	}
	for name, change := range map[string]func(*Entry){
		"copied repo":    func(e *Entry) { e.Spec.Args[1] = a.Location.Project },
		"command":        func(e *Entry) { e.Spec.Command = "/opt/aoci" },
		"environment":    func(e *Entry) { e.Spec.Env = map[string]string{"MODE": "debug"} },
		"extra argument": func(e *Entry) { e.Spec.Args = append(e.Spec.Args, "--verbose") },
		"global":         func(e *Entry) { e.Location = Location{Client: ClientCodex, Scope: ScopeUser} },
	} {
		t.Run(name, func(t *testing.T) {
			other := entry("/work/b")
			change(&other)
			if !groupRows([]Entry{a, other}, nil)[0].Drift {
				t.Fatal("unexpectedly hid a configuration difference")
			}
		})
	}
}

func TestCopyProjectAOCIUsesEachTargetRepo(t *testing.T) {
	from := Location{Client: ClientCodex, Scope: ScopeProject, Project: t.TempDir()}
	req := ApplyRequest{Name: "aoci", Origin: "copy:" + from.Key(), SourceClient: ClientCodex,
		Spec: Spec{Command: "aoci", Args: []string{"--repo", from.Project, "mcp"}}}
	for i := 0; i < 2; i++ {
		req.Targets = append(req.Targets, Location{Client: ClientCodex, Scope: ScopeProject, Project: t.TempDir()})
	}
	plan := Plan(req)
	if !plan.CanApply || len(plan.Items) != len(req.Targets) {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	for _, item := range plan.Items {
		if !strings.Contains(item.After, item.Location.Project) || strings.Contains(item.After, from.Project) {
			t.Fatalf("preview points to the wrong repo: %s", item.After)
		}
	}
	if err := Apply(req); err != nil {
		t.Fatal(err)
	}
	for _, item := range plan.Items {
		data, err := os.ReadFile(item.File)
		if err != nil || strings.TrimSpace(string(data)) != strings.TrimSpace(item.After) {
			t.Fatalf("write did not match preview: %s, %v", data, err)
		}
	}
	if req.Spec.Args[1] != from.Project {
		t.Fatal("copy modified source arguments")
	}
}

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
