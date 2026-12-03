package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hatch/ai/prompts"
	"hatch/core/config"
)

func TestDiagnoseHostUsesSanitizedTraceAndPromptOverride(t *testing.T) {
	const override = "fixture system prompt"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 2 {
			t.Error("expected a system and user message")
			http.Error(w, "invalid fixture request", http.StatusBadRequest)
			return
		}
		if request.Messages[0].Content != override || !strings.Contains(request.Messages[1].Content, "~/Downloads") {
			t.Error("expected prompt override and redacted home path")
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"status\":\"healthy\",\"summary\":\"正常\"}"}}]}`))
	}))
	defer server.Close()
	a := NewApp()
	a.cfg = config.Default()
	a.cfg.TraceLogDir = t.TempDir()
	a.cfg.AI = config.AIConfig{Enabled: true, BaseURL: server.URL, APIKey: "fixture", Model: "fixture"}
	a.cfg.PromptTemplates = map[string]string{prompts.OpDiagnoseHost: override}
	result, err := a.DiagnoseHostStatus("访问 /Users/private-test-account/Downloads 时卡顿")
	if err != nil || result.Summary != "正常" || result.Model != "fixture" || result.GeneratedAt == 0 {
		t.Fatalf("unexpected diagnosis status %q: %v", result.Status, err)
	}

	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		traces := a.GetAITraces()
		if len(traces) == 1 {
			trace := traces[0]
			if trace.Op != prompts.OpDiagnoseHost || trace.SystemPrompt != override {
				t.Fatal("diagnosis trace did not record the operation and override")
			}
			for _, forbidden := range []string{"private-test-account", `"command"`, `"address"`, `"startToken"`, `"service"`} {
				if strings.Contains(trace.UserPrompt, forbidden) {
					t.Errorf("trace contains forbidden field or value %q", forbidden)
				}
			}
			return
		}
		select {
		case <-deadline:
			t.Fatal("diagnosis trace was not persisted")
		case <-tick.C:
		}
	}
}
