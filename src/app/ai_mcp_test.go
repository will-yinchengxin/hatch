package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hatch/ai/mcp"
	"hatch/core/config"
	"hatch/core/fsutil"
)

func TestMCPMetaParkingMirrorAndPrune(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a := &App{cfg: &config.Config{LegacyMCPServers: []config.LegacyMCPServer{{ID: "mysql"}, {ID: "keep"}}}}

	if err := a.updateMCPMeta("ctx", func(m *config.MCPMeta) {
		m.Parked = map[string]string{"claude:user": `{"command":"npx"}`}
	}, "mysql"); err != nil {
		t.Fatal(err)
	}
	if got := a.mcpParked("ctx", "claude:user"); got != `{"command":"npx"}` {
		t.Fatalf("parked = %q", got)
	}
	mirror := filepath.Join(fsutil.AppDataPath("mcp-parked"), "ctx.json")
	if data, err := os.ReadFile(mirror); err != nil || !strings.Contains(string(data), "npx") {
		t.Fatalf("mirror = %s %v", data, err)
	}
	if len(a.cfg.LegacyMCPServers) != 1 || a.cfg.LegacyMCPServers[0].ID != "keep" {
		t.Fatalf("legacy = %+v", a.cfg.LegacyMCPServers)
	}

	if err := a.updateMCPMeta("ctx", func(m *config.MCPMeta) { delete(m.Parked, "claude:user") }, ""); err != nil {
		t.Fatal(err)
	}
	if len(a.cfg.MCPMeta) != 0 {
		t.Fatalf("empty overlay not pruned: %+v", a.cfg.MCPMeta)
	}
	if _, err := os.Stat(mirror); !os.IsNotExist(err) {
		t.Fatalf("mirror not removed: %v", err)
	}
}

func TestMCPCodexToggleThroughApp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("[mcp_servers.docs]\nurl = \"https://x/mcp\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: &config.Config{}}
	key := mcp.Location{Client: mcp.ClientCodex, Scope: mcp.ScopeUser}.Key()
	if err := a.SetMCPEnabled("docs", key, false); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range a.GetMCPInventory(false).Rows {
		for _, e := range r.Entries {
			if r.Name == "docs" && e.LocationKey == key {
				found = true
				if e.Enabled {
					t.Fatalf("docs still enabled: %+v", e)
				}
			}
		}
	}
	if !found {
		t.Fatal("docs entry missing from inventory")
	}
	if len(a.cfg.MCPMeta) != 0 {
		t.Fatalf("codex toggle must not park: %+v", a.cfg.MCPMeta)
	}
	if _, err := a.findMCPEntry("docs", key); err != nil {
		t.Fatal(err)
	}
}

func TestClaudeParkBeforeRemoveAndRollback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("PATH", home)
	client := filepath.Join(home, ".claude.json")
	original := "{\"mcpServers\":{\"safe\":{\"command\":\"fake-server\"}}}"
	if err := os.WriteFile(client, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.cfg = config.Default()
	key := mcp.Location{Client: mcp.ClientClaude, Scope: mcp.ScopeUser}.Key()
	dir := fsutil.AppDataPath("mcp-parked")
	if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("block"), 0600); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(home, "claude")
	mock := "#!/bin/sh\n[ -s \"$HOME/Library/Application Support/Hatch/mcp-parked/safe.json\" ] || exit 9\n[ -s \"$HOME/Library/Application Support/Hatch/config.json\" ] || exit 10\necho seen > \"$HOME/called\"\n"
	writeCLI := func(action string) {
		if err := os.WriteFile(cli, []byte(mock+action), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeCLI("exit 1\n")
	if err := a.SetMCPEnabled("safe", key, false); err == nil {
		t.Fatal("parking failure swallowed")
	}
	if _, err := os.Stat(filepath.Join(home, "called")); !os.IsNotExist(err) {
		t.Fatal("removed before save")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := a.SetMCPEnabled("safe", key, false); err == nil || a.mcpParked("safe", key) != "" {
		t.Fatal("CLI failure did not roll back")
	}
	if _, err := os.Stat(filepath.Join(home, "called")); err != nil {
		t.Fatal("missing durable copy at CLI invocation")
	}
	if b, _ := os.ReadFile(client); string(b) != original {
		t.Fatal("client changed")
	}
	writeCLI("echo '{}' > \"$HOME/.claude.json\"\n")
	if err := a.SetMCPEnabled("safe", key, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.mcpParked("safe", key), "fake-server") {
		t.Fatal("lost parked entry")
	}
}
