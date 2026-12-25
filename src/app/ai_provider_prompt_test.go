package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hatch/ai/prompts"
	"hatch/core/config"
	"hatch/core/fsutil"
)

func TestGeneratePrompt(t *testing.T) {
	a := NewApp()
	a.cfg = config.Default()
	if _, err := a.GeneratePrompt("  "); err == nil {
		t.Fatal("empty input accepted")
	}
	if _, err := a.GeneratePrompt("描述"); err == nil {
		t.Fatal("unconfigured provider accepted")
	}
	const custom = "生成测试提示词"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 || req.Messages[0].Content != custom || req.Messages[1].Content != "描述" {
			t.Error("unexpected request")
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"  可复制的指令  "}}]}`))
	}))
	defer server.Close()
	a.cfg.TraceLogDir = t.TempDir()
	a.cfg.AI = config.AIConfig{Enabled: true, BaseURL: server.URL, APIKey: "fixture", Model: "fixture"}
	a.cfg.PromptTemplates = map[string]string{prompts.OpGeneratePrompt: custom}
	got, err := a.GeneratePrompt(" 描述 ")
	if err != nil || got != "可复制的指令" || a.cfg.PromptTemplates[prompts.OpGeneratePrompt] != custom {
		t.Fatalf("draft %q: %v", got, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if traces := a.GetAITraces(); len(traces) == 1 && traces[0].Op == prompts.OpGeneratePrompt && traces[0].SystemPrompt == custom {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("missing generation trace")
}

func TestSaveAIProvidersEnablesOnlyFirstValidSelection(t *testing.T) {
	a := runtimeApp(t)
	p := config.AIProvider{ID: "first", BaseURL: "https://example.invalid", APIKey: "fixture", Model: "model"}
	q := p
	q.ID = "other"
	if err := a.SaveAIProviders([]config.AIProvider{q, p}, p.ID); err != nil || !loadTestConfig(t).AI.Enabled || !a.GetConfig().AI.Enabled {
		t.Fatal("first provider did not enable AI", err)
	}
	ai := a.GetConfig().AI
	ai.Enabled = false
	if err := a.SaveAIConfig(ai); err != nil {
		t.Fatal(err)
	}
	p.Model = "edited"
	for _, id := range []string{p.ID, q.ID, ""} {
		providers := []config.AIProvider{p, q}
		if id == "" {
			providers = nil
		}
		if err := a.SaveAIProviders(providers, id); err != nil || a.GetConfig().AI.Enabled || loadTestConfig(t).AI.Enabled {
			t.Fatal("explicit disable lost", id, err)
		}
	}
	for _, field := range []string{"url", "key", "model", "missing"} {
		t.Run(field, func(t *testing.T) {
			a := runtimeApp(t)
			bad := p
			switch field {
			case "url":
				bad.BaseURL = " "
			case "key":
				bad.APIKey = ""
			case "model":
				bad.Model = "  "
			case "missing":
				bad.ID = "unselected"
			}
			if err := a.SaveAIProviders([]config.AIProvider{q, bad}, p.ID); err != nil || a.GetConfig().AI.Enabled {
				t.Fatal("incomplete or unselected provider enabled AI", err)
			}
		})
	}
}

func TestProviderSwitchIntentSurvivesDeletionAndRestart(t *testing.T) {
	a := runtimeApp(t)
	if err := a.SaveAITraceRetainDays(9); err != nil {
		t.Fatal(err)
	}
	p := config.AIProvider{ID: "one", BaseURL: "https://example.invalid", APIKey: "fixture", Model: "model"}
	save := func() {
		t.Helper()
		if err := a.SaveAIProviders([]config.AIProvider{p}, p.ID); err != nil {
			t.Fatal(err)
		}
	}
	p.Model = ""
	save()
	if a.GetAIProviders().AIEnabled {
		t.Fatal("enabled incomplete service")
	}
	p.Model = "model"
	save()
	if !a.GetAIProviders().AIEnabled {
		t.Fatal("completing a service did not enable AI")
	}
	ai := a.GetConfig().AI
	ai.Enabled = false
	if err := a.SaveAIConfig(ai); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveAIProviders(nil, p.ID); err != nil {
		t.Fatal(err)
	}
	restart := func() {
		a = NewApp()
		a.cfg = loadTestConfig(t)
		a.migrateAIProviders()
	}
	restart()
	if got := a.GetAIProviders(); got.AIEnabled || len(got.Providers) != 0 || got.ActiveProviderID != "" {
		t.Fatal("deleted service resurrected")
	}
	if got := a.GetConfig().AI; got != (config.AIConfig{UserSetEnabled: true, TraceRetainDays: 9}) {
		t.Fatal("stale credentials or lost intent")
	}
	p.ID = "two"
	save()
	restart()
	if got := a.GetAIProviders(); got.AIEnabled || len(got.Providers) != 1 || got.ActiveProviderID != p.ID {
		t.Fatal("lost explicit disable on re-add")
	}
}

func TestLegacyDisabledAIStaysDisabledAfterProviderEdit(t *testing.T) {
	for kind, raw := range map[string]string{
		"providers": `{"ai":{"enabled":false},"activeProviderId":"one","aiProviders":[
			{"id":"one","baseUrl":"https://one.invalid","apiKey":"fixture","model":"original"},
			{"id":"two","baseUrl":"https://two.invalid","apiKey":"fixture","model":"other"}]}`,
		"credentials": `{"ai":{"enabled":false,"baseUrl":"https://one.invalid","apiKey":"fixture","model":"original"}}`,
	} {
		for _, source := range []string{"startup", "restore"} {
			t.Run(kind+"/"+source, func(t *testing.T) {
				a := runtimeApp(t)
				path := fsutil.AppDataPath("config.json")
				if source == "startup" {
					if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
						t.Fatal(err)
					}
					a.startup(context.Background())
				} else {
					archive := workbenchArchive(t, map[string]any{"config.json": json.RawMessage(raw)})
					if _, err := a.ImportBackup(archive); err != nil {
						t.Fatal(err)
					}
				}
				cfg := a.GetConfig()
				if cfg.AI.Enabled || !cfg.AI.UserSetEnabled {
					t.Fatal("legacy off intent was lost on load")
				}
				providers := cfg.AIProviders
				if len(providers) == 0 {
					providers = []config.AIProvider{{ID: "one", BaseURL: cfg.AI.BaseURL, APIKey: cfg.AI.APIKey, Model: cfg.AI.Model}}
				}
				if len(providers) == 1 {
					providers = append(providers, config.AIProvider{ID: "two", BaseURL: "https://two.invalid", APIKey: "fixture", Model: "other"})
				}
				providers[0].Model = "edited"
				for _, id := range []string{providers[0].ID, providers[1].ID} {
					if err := a.SaveAIProviders(providers, id); err != nil {
						t.Fatal(err)
					}
					if got := a.GetAIProviders(); got.AIEnabled || got.ActiveProviderID != id || got.Providers[0].Model != "edited" {
						t.Fatal("edit or switch changed off state")
					}
					data, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					var disk config.Config
					if err := json.Unmarshal(data, &disk); err != nil || disk.AI.Enabled || !disk.AI.UserSetEnabled {
						t.Fatal("switch intent not persisted", err)
					}
				}
			})
		}
	}
}

func TestSetAIEnabledPreservesCredentialsAndRetention(t *testing.T) {
	a := runtimeApp(t)
	p := config.AIProvider{ID: "one", BaseURL: "https://one.invalid", APIKey: "fixture", Model: "original"}
	if err := a.SaveAIProviders([]config.AIProvider{p}, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveRetentionPolicy(29, 15, 51); err != nil {
		t.Fatal(err)
	}
	want := a.GetConfig().AI
	if want.TraceRetainDays != 29 || !want.Enabled {
		t.Fatal("unexpected initial settings")
	}
	for _, enabled := range []bool{false, true} {
		if err := a.SetAIEnabled(enabled); err != nil {
			t.Fatal(err)
		}
		want.Enabled, want.UserSetEnabled = enabled, true
		for _, cfg := range []*config.Config{a.GetConfig(), loadTestConfig(t)} {
			if cfg.AI != want || cfg.ActiveProviderID != p.ID || len(cfg.AIProviders) != 1 || cfg.AIProviders[0] != p {
				t.Fatal("switch overwrote provider or retention settings")
			}
		}
	}
}

func TestAutoEnableRequiresFirstCompleteConfiguration(t *testing.T) {
	a := runtimeApp(t)
	p := config.AIProvider{ID: "one", BaseURL: "https://one.invalid", APIKey: "fixture", Model: "model"}
	if err := a.SaveAIProviders([]config.AIProvider{p}, "missing"); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveAIProviders([]config.AIProvider{p}, p.ID); err != nil || a.GetAIProviders().AIEnabled {
		t.Fatal("switching to an existing complete provider enabled AI", err)
	}
}
