package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"hatch/ai/prompts"
	"hatch/core/config"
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
