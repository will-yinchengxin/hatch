package diagnostics

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"hatch/core/config"
)

func TestCheckScriptHealthHTTPStatus(t *testing.T) {
	for _, code := range []int{http.StatusNoContent, http.StatusServiceUnavailable} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
		}))
		meta := config.ScriptMeta{HealthURL: server.URL}
		result := CheckScript("/demo", meta)
		server.Close()
		if !result.HasAnnotations || result.HealthStatus != code ||
			result.HealthOK != (code == http.StatusNoContent) || result.HealthError != "" {
			t.Errorf("unexpected health result for %d: %+v", code, result)
		}
	}
}
