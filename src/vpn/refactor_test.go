package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const validRuleSuggestion = `{"add":{"rules":[{"rule":"DOMAIN,fixture.example,DIRECT"}]},"tests":[{"input":"fixture.example","expect":"DIRECT"}]}`

func TestAISuggestionRetriesWithValidationFeedback(t *testing.T) {
	m, _ := setupClashDir(t, "/nonexistent/hatch-test.sock")
	state, err := m.ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	const invalid = `{"add":{"rules":[{"rule":"IP-CIDR,999.1.1.1,DIRECT"}]}}`
	for _, tc := range []struct {
		name      string
		recover   bool
		wantCalls int
	}{
		{name: "retry succeeds", recover: true, wantCalls: 2},
		{name: "exhaustion returns validation error", wantCalls: suggestionAttempts},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			preview, err := m.SuggestRuleChange(context.Background(), "fixture", state.Draft, "system", func(_ context.Context, sys, user string) (string, error) {
				calls++
				var input map[string]any
				if err := json.Unmarshal([]byte(user), &input); err != nil || sys != "system" || input["instruction"] != "fixture" {
					t.Fatalf("invalid AI input: %s, %s, %v", sys, user, err)
				}
				if calls == 1 && input["feedback"] != "" || calls > 1 && !strings.Contains(input["feedback"].(string), "999.1.1.1") {
					t.Fatalf("invalid feedback on attempt %d: %v", calls, input["feedback"])
				}
				if calls == 2 && tc.recover {
					return validRuleSuggestion, nil
				}
				return invalid, nil
			})
			if calls != tc.wantCalls {
				t.Fatalf("attempt count %d, want %d", calls, tc.wantCalls)
			}
			if tc.recover {
				if err != nil || len(preview.Tests) != 1 || !preview.Tests[0].Pass {
					t.Fatalf("retry: %+v, %v", preview, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "999.1.1.1") {
				t.Fatalf("exhaustion: %v", err)
			}
		})
	}
}

func TestAIEnhanceSuggestionStopsOnContextCancellation(t *testing.T) {
	m, _ := setupClashDir(t, "/nonexistent/hatch-test.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	_, err := m.SuggestEnhanceEdit(ctx, "merge.yaml", "fixture", "system", func(got context.Context, _, _ string) (string, error) {
		calls++
		if got != ctx {
			t.Fatal("model callback did not receive caller context")
		}
		cancel()
		return "invalid YAML: [", nil
	})
	if calls != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request: calls=%d, error=%v", calls, err)
	}
	// An already canceled request returns before even loading an enhancement.
	if _, err := m.SuggestEnhanceEdit(ctx, "missing.yaml", "fixture", "system", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request read missing file: %v", err)
	}
}

func TestRuleSuggestionStagesKeepStructuredDiagnostics(t *testing.T) {
	m, _ := setupClashDir(t, "/nonexistent/hatch-test.sock")
	state, err := m.ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	original := cloneDraft(state.Draft)
	s := suggestion(t, `{"summary":" fixture ","remove":{"hosts":[" OLD.COM "]},"add":{"rules":[{"rule":"DOMAIN,fixture.example,DIRECT"}],"tun":["10.0.0.5/24"]},"tests":[{"input":"fixture.example","expect":"REJECT"},{"input":"10.0.0.8","expect":"BYPASS"}]}`)
	p, err := m.VerifyRuleSuggestion(state.Draft, s)
	want := []RuleChange{{"hosts", "remove", "old.com"}, {"rules", "add", "DOMAIN,fixture.example,DIRECT"}, {"tun", "add", "10.0.0.5/24"}}
	if err == nil || !strings.Contains(err.Error(), "fixture.example") || p.Summary != "fixture" || !reflect.DeepEqual(p.Changes, want) ||
		len(p.Tests) != 2 || p.Tests[0].Pass || p.Tests[0].Actual != "DIRECT" || !p.Tests[1].Pass || !reflect.DeepEqual(state.Draft, original) {
		t.Fatalf("diagnostic regression: %+v, %v", p, err)
	}
}

func TestHealthReusesOneCoreSnapshot(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls[r.URL.Path]++
		mu.Unlock()
		if r.URL.Path == "/proxies" {
			// The health connection check still uses /version when proxies fail.
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"version":"fixture"}`)
	})
	m, dir := setupClashDir(t, socket)
	m.BackupDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "verge.yaml"), []byte("enable_system_proxy: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	report := m.CheckHealth()
	mu.Lock()
	defer mu.Unlock()
	wantCalls := map[string]int{"/version": 1, "/proxies": 1, "/configs": 1, "/connections": 1}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("repeated core queries: %+v", calls)
	}
	var checks []string
	for _, c := range report.Checks {
		checks = append(checks, c.ID+"/"+c.Status)
	}
	wantChecks := []string{"app-dir/ok", "profile/ok", "mode/ok", "core/ok", "node/warn", "subscription/ok", "backup/warn"}
	if !reflect.DeepEqual(checks, wantChecks) || report.Overall != "warn" || len(report.Actions) != 1 || report.Actions[0].Tab != "backup" {
		t.Fatalf("health report: %+v", report)
	}
}

func TestHealthExpiryAndSeverityStages(t *testing.T) {
	now := time.Unix(900000, 0)
	expired := checkHealthExpiry(now, now.Add(-48*time.Hour).Unix())
	warn := checkHealthExpiry(now, now.Add(7*24*time.Hour).Unix())
	ok := checkHealthExpiry(now, now.Add(8*24*time.Hour).Unix())
	if expired.Status != "error" || warn.Status != "warn" || ok.Status != "ok" || summarizeHealth([]HealthCheck{expired, warn, ok}).Overall != "error" {
		t.Fatalf("expiry checks: %+v, %+v, %+v", expired, warn, ok)
	}
}

func TestStatusMetadataAndFallbackStages(t *testing.T) {
	dir := t.TempDir()
	const profiles = `current: sub
items:
- uid: sub
  extra: {upload: 2, download: 5, total: 10, expire: 123}
  selected: [{name: Proxy, now: Cached}]
`
	if err := os.WriteFile(filepath.Join(dir, "clash-verge.yaml"), []byte("tun: {inet4-route-exclude-address: [10.0.0.0/8]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := readStatusMetadata(dir, []byte(profiles))
	applyLiveStatus(&s, liveStatusResponses{}, []byte(profiles))
	applyCoreConfig(&s, dir, []byte(`{"mode":"RULE"}`))
	if s.Upload != 2 || s.Download != 5 || s.Total != 10 || s.ExpireAt != 123 || s.CurrentGroup != "Proxy" || s.CurrentNode != "Cached" ||
		s.Mode != "rule" || !reflect.DeepEqual(s.TUNExcludedCIDRs, []string{"10.0.0.0/8"}) {
		t.Fatalf("status snapshot: %+v", s)
	}
}

func TestApplyLiveStatus(t *testing.T) {
	profiles := []byte("current: sub\nitems:\n- uid: sub\n  selected: [{name: Proxy, now: Cached}]\n")
	proxies := []byte(`{"proxies":{"Live":{"type":"Selector","now":"Current","all":["Current"]},"Current":{"type":"Shadowsocks","history":[{"delay":42}]}}}`)
	version := []byte(`{"version":"fixture"}`)
	connections := decodeConnectionTotals([]byte(`{"connections":[{},{}],"uploadTotal":100,"downloadTotal":200}`))
	cached := ProxyGroup{Name: "Proxy", Node: "Cached"}
	for _, tc := range []struct {
		name        string
		live        liveStatusResponses
		group       ProxyGroup
		coreVersion string
	}{
		{"all responses", liveStatusResponses{proxies: proxies, version: version, connections: connections},
			ProxyGroup{Name: "Live", Node: "Current", Type: "select", Delay: 42}, "fixture"},
		{"proxies unavailable", liveStatusResponses{version: version, connections: connections}, cached, "fixture"},
		{"proxies and version unavailable", liveStatusResponses{connections: connections}, cached, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var status Status
			applyLiveStatus(&status, tc.live, profiles)
			if status.CoreOnline != (tc.coreVersion != "") || status.CoreVersion != tc.coreVersion {
				t.Errorf("core online = %t, version = %q, want version %q", status.CoreOnline, status.CoreVersion, tc.coreVersion)
			}
			if status.Connections != 2 || status.SessionUpload != 100 || status.SessionDownload != 200 {
				t.Errorf("connections = %d, upload = %d, download = %d, want 2, 100, 200",
					status.Connections, status.SessionUpload, status.SessionDownload)
			}
			if !reflect.DeepEqual(status.ProxyGroups, []ProxyGroup{tc.group}) ||
				status.CurrentGroup != tc.group.Name || status.CurrentNode != tc.group.Node || status.NodeDelay != tc.group.Delay {
				t.Errorf("proxy status = %+v, want current group %+v", status, tc.group)
			}
		})
	}
}
