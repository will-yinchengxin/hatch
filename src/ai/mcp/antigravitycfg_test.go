package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAntigravityMCPConfigLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := filepath.Join(home, "workspace")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	global := Location{Client: "antigravity", Scope: ScopeUser}
	workspace := Location{Client: "antigravity", Scope: ScopeProject, Project: project}
	path := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	initial := `{"custom":9007199254740993,"mcpServers":{"existing":{"url":"https://example.invalid/original","timeoutSeconds":62,"allowTools":["lookup"],"disabled":true},"other":{"command":"/usr/bin/true"}}}`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	req := ApplyRequest{Name: "existing", Spec: Spec{URL: "https://example.invalid/mcp", ToolTimeoutSec: 62}, Targets: []Location{global, workspace}}
	plan := Plan(req)
	if !plan.CanApply || len(plan.Items) != 2 || plan.Items[0].Action != "update" || plan.Items[1].Action != "add" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if read() != initial {
		t.Fatal("preview mutated client config")
	}
	if err := Apply(req); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`9007199254740993`, `"allowTools"`, `"other"`, `"disabled": true`, `"serverUrl": "https://example.invalid/mcp"`, `"timeoutSeconds": 62`} {
		if !strings.Contains(read(), want) {
			t.Errorf("saved config missing %s", want)
		}
	}
	inv := Scan(ScanOptions{ExtraProjects: []string{project}})
	found := false
	for _, row := range inv.Rows {
		if row.Name != req.Name {
			continue
		}
		if len(row.Entries) != 2 || row.Entries[0].LocationKey != global.Key() || row.Entries[0].Enabled || row.Entries[1].LocationKey != workspace.Key() || !row.Entries[1].Enabled {
			t.Fatalf("unexpected entries: %+v", row.Entries)
		}
		found = true
		break
	}
	if !found {
		t.Fatal("Antigravity entry missing from inventory")
	}
	if parked, err := SetEnabled(req.Name, global, true, ""); err != nil || parked != "" || strings.Contains(read(), `"disabled"`) {
		t.Fatalf("native enable failed: %q %v", parked, err)
	}
	if parked, err := SetEnabled(req.Name, global, false, ""); err != nil || parked != "" || !strings.Contains(read(), `"disabled": true`) {
		t.Fatalf("native disable failed: %q %v", parked, err)
	}
	if err := Remove(req.Name, global); err != nil || strings.Contains(read(), `"existing"`) || !strings.Contains(read(), `"other"`) {
		t.Fatalf("remove failed: %v", err)
	}
	req.Spec.Transport = TransportSSE
	if Plan(req).CanApply {
		t.Fatal("Antigravity accepted SSE")
	}
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	req.Spec.Transport = TransportHTTP
	if Plan(req).CanApply || Apply(req) == nil || read() != "{" {
		t.Fatal("malformed client config was accepted or replaced")
	}
}

func TestParseAntigravityMCPJSON(t *testing.T) {
	res, err := Parse(`{"mcpServers":{"remote":{"serverUrl":"https://example.invalid/mcp","timeoutSeconds":39,"disabled":true,"allowTools":["lookup"]}}}`)
	if err != nil || len(res.Drafts) != 1 {
		t.Fatalf("parse: %+v, %v", res, err)
	}
	draft := res.Drafts[0]
	if draft.SourceClient != "antigravity" || draft.Spec.URL == "" || draft.Spec.ToolTimeoutSec != 39 || draft.Spec.Extra["allowTools"] == nil || draft.Spec.Extra["disabled"] != nil {
		t.Fatalf("unexpected draft: %+v", draft)
	}
}

func TestParseAntigravityMCPCommand(t *testing.T) {
	res, err := Parse(`agy mcp add --env NAME=example fixture -- npx -y example-server --flag "two words"`)
	if err != nil || len(res.Drafts) != 1 {
		t.Fatalf("parse: %+v, %v", res, err)
	}
	draft := res.Drafts[0]
	if draft.SourceClient != ClientAntigravity || draft.Spec.Command != "npx" || draft.Spec.Env["NAME"] != "example" ||
		strings.Join(draft.Spec.Args, "|") != "-y|example-server|--flag|two words" {
		t.Fatalf("unexpected draft: %+v", draft)
	}
}
