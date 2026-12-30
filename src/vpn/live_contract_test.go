package vpn

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCloseOnlyAfterSuccessfulSwitch(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		reject         bool
		want           int32
	}{
		{"enabled", "auto_close_connection: true", false, 2},
		{"disabled", "auto_close_connection: false", false, 0},
		{"absent", "", false, 0},
		{"missing-key", "enable_system_proxy: true", false, 0},
		{"rejected", "auto_close_connection: true", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var closes, switches atomic.Int32
			sock := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "PATCH /configs", "PUT /proxies/Proxy":
					switches.Add(1)
					if tc.reject {
						w.WriteHeader(400)
						return
					}
					w.WriteHeader(204)
				case "DELETE /connections":
					if closes.Add(1) != switches.Load() {
						t.Error("close out of order")
					}
					w.WriteHeader(502) // best effort
				default:
					t.Error("unexpected request", r.Method, r.URL.Path)
				}
			})
			m, dir := setupClashDir(t, sock)
			if tc.settings != "" {
				writeFixture(t, filepath.Join(dir, "verge.yaml"), tc.settings)
			}
			if err := m.SetMode("global"); (err != nil) != tc.reject {
				t.Fatal("mode", err)
			}
			if err := m.SelectNode("Proxy", "Tokyo"); (err != nil) != tc.reject {
				t.Fatal("node", err)
			}
			if closes.Load() != tc.want || switches.Load() != 2 {
				t.Fatalf("switches=%d closes=%d", switches.Load(), closes.Load())
			}
		})
	}
}

func TestSystemProxyParsing(t *testing.T) {
	for _, key := range []string{"HTTPEnable", "HTTPSEnable", "SOCKSEnable"} {
		input := "<dictionary> {\n ExceptionsList : <array> {\n 0 : *.local\n }\n " + key + " : 1\n}"
		if enabled, ok := parseSystemProxy(input); !ok || !enabled {
			t.Error(key)
		}
	}
	for _, input := range []string{"<dictionary> {\n}", "<dictionary> {\nHTTPEnable : 0\n__SCOPED__ : <dictionary> {\nHTTPEnable : 1\n}\n}"} {
		if enabled, ok := parseSystemProxy(input); !ok || enabled {
			t.Error("false positive", input)
		}
	}
	for _, input := range []string{"", "error", "<dictionary> {\nHTTPEnable : 1", "<dictionary> {\nHTTPEnable : unknown\n}"} {
		if _, ok := parseSystemProxy(input); ok {
			t.Error("invalid probe accepted", input)
		}
	}
}

func TestLiveStatusAndMetadata(t *testing.T) {
	for _, tc := range []struct {
		mode, group, node     string
		tun, probeOK, enabled bool
	}{
		{"global", "GLOBAL", "Tokyo", false, true, false},
		{"rule", "Proxy", "Osaka", true, true, true},
		{"global", "GLOBAL", "Tokyo", false, false, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			sock := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/version":
					io.WriteString(w, `{"version":"fixture"}`)
				case "/configs":
					fmt.Fprintf(w, `{"mode":%q,"tun":{"enable":%t,"route-exclude-address":[]}}`, strings.ToUpper(tc.mode), tc.tun)
				case "/proxies":
					io.WriteString(w, `{"proxies":{"GLOBAL":{"type":"Selector","now":"Tokyo","all":["Tokyo"]},"Proxy":{"type":"Selector","now":"Osaka","all":["Osaka"],"fixed":"Osaka"},"Tokyo":{"type":"Shadowsocks","history":[{"delay":15}]}}}`)
				case "/connections":
					io.WriteString(w, `{"connections":[{"metadata":{"destinationPort":"443","network":"tcp","type":"Tun","dnsMode":"fake-ip"}}]}`)
				default:
					t.Error(r.URL.Path)
				}
			})
			m, dir := setupClashDir(t, sock)
			m.proxyProbe = func() (bool, bool) { return tc.enabled, tc.probeOK }
			writeFixture(t, filepath.Join(dir, "verge.yaml"), fmt.Sprintf("enable_system_proxy: %t\nenable_tun_mode: %t\n", !tc.enabled, !tc.tun))
			writeFixture(t, filepath.Join(dir, "clash-verge.yaml"), "tun: {route-exclude-address: [10.0.0.0/8]}\n")
			s := m.ReadStatus()
			wantProxy := tc.enabled
			if !tc.probeOK {
				wantProxy = !tc.enabled
			} // verge.yaml fallback
			if !s.CoreOnline || s.CurrentGroup != tc.group || s.CurrentNode != tc.node || s.TUNEnabled != tc.tun || len(s.TUNExcludedCIDRs) != 0 || s.SystemProxyEnabled != wantProxy || tc.mode == "global" && s.NodeDelay != 15 {
				t.Fatalf("status=%+v", s)
			}
			groups, err := m.LiveGroups()
			if err != nil || len(groups) != 2 || groups[1].Fixed != "Osaka" {
				t.Fatalf("groups=%+v %v", groups, err)
			}
			connections, err := m.Connections()
			if err != nil || len(connections) != 1 {
				t.Fatalf("connections=%+v %v", connections, err)
			}
			md := connections[0].Metadata
			if md.DestinationPort != "443" || md.Network != "tcp" || md.Type != "Tun" || md.DNSMode != "fake-ip" {
				t.Fatalf("metadata=%+v", md)
			}
		})
	}
}

func TestHealthCoreAPI(t *testing.T) {
	for _, broken := range []string{"", "/version", "/configs", "/proxies"} {
		t.Run("failed"+broken, func(t *testing.T) {
			socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == broken {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				io.WriteString(w, `{"mode":"rule","version":"fixture","proxies":{"Proxy":{"type":"Selector","now":"A"}}}`)
			})
			m, dir := setupClashDir(t, socket)
			m.BackupDir = t.TempDir()
			path := filepath.Join(dir, "profiles.yaml")
			writeFixture(t, path, strings.Replace(readFixture(t, path), "type: remote", "type: remote\n  selected: [{name: Cached, now: Stale}]", 1))
			report := m.CheckHealth()
			if broken == "" {
				if report.CoreHealth.Status != "ok" {
					t.Fatalf("healthy api: %+v", report)
				}
				return
			}
			if report.Overall == "ok" || report.CoreHealth.Status != "warn" || !strings.Contains(report.CoreHealth.Detail, broken) || !strings.Contains(report.CoreHealth.Detail, "502") {
				t.Fatalf("partial health: %+v", report)
			}
			for _, check := range report.Checks {
				if check.Status == "warn" && strings.Contains(check.Detail, broken) && strings.Contains(check.Detail, "502") {
					return
				}
			}
			t.Fatal("no visible warning for failed endpoint")
		})
	}
}

func TestInvalidExplicitDirNeverFallsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	auto := DefaultAppDir()
	if !strings.HasPrefix(auto, home+string(os.PathSeparator)) {
		t.Fatal("fixture is not isolated")
	}
	if err := os.MkdirAll(auto, 0700); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(auto, "verge.yaml"), "enable_system_proxy: true\n")
	before := snapshotFiles(t, auto)
	for _, name := range []string{"missing", "file"} {
		m := Manager{AppDir: filepath.Join(home, name), BackupDir: t.TempDir()}
		if name == "file" {
			writeFixture(t, m.AppDir, "test")
		}
		if dir, err := m.DataDir(); err == nil || dir != "" || m.EffectiveAppDir() != "" {
			t.Fatal("fell back to", dir)
		}
		if err := m.WriteConfigFile("verge.yaml", "enable_system_proxy: false"); err == nil {
			t.Fatal("wrote to default directory")
		}
		if _, err := m.ImportBackup(filepath.Join(home, "missing.zip")); err == nil || !strings.Contains(err.Error(), m.AppDir) {
			t.Fatal("restore ignored invalid directory", err)
		}
		m.sockets = []string{serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) { t.Error("invalid directory reached controller") })}
		if err := m.SetMode("global"); err == nil {
			t.Fatal("invalid directory allowed live control")
		}
		if s := m.ReadStatus(); s.CoreOnline || s.SystemProxyEnabled {
			t.Fatalf("cross-instance status: %+v", s)
		}
	}
	after := snapshotFiles(t, auto)
	if len(after) != len(before) || after[filepath.Join(auto, "verge.yaml")] != before[filepath.Join(auto, "verge.yaml")] {
		t.Fatal("default instance changed")
	}
}

func TestRuleValidationAndPredictionConfidence(t *testing.T) {
	for _, rule := range []RuleItem{ParseRule("FINAL,Proxy"), {Type: "final", Target: "DIRECT"}, {Raw: "  final , DIRECT"}} {
		if _, err := normalizeRule(rule); err == nil || !strings.Contains(err.Error(), "MATCH") {
			t.Fatal("FINAL should recommend MATCH", err)
		}
	}
	if hit, certain := evalRule("FINAL,Proxy", "test", nil, ""); hit || certain {
		t.Fatal("FINAL treated as a match")
	}
	rules := []string{"RULE-SET,work,DIRECT", "PROCESS-NAME,Mail,DIRECT", "GEOSITE,cn,DIRECT", "NETWORK,tcp,DIRECT", "AND,((NETWORK,TCP)),DIRECT", "OR,((NETWORK,TCP)),DIRECT", "NOT,((NETWORK,TCP)),DIRECT", "MATCH,Proxy"}
	var s RuleSuggestion
	s.Tests = append(s.Tests, struct{ Input, Expect string }{"example.com", "Proxy"})
	var p RuleAIPreview
	if err := verifyRuleMatches(RulesDraft{}, s, rules, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Tests) != 1 || !p.Tests[0].Uncertain || !strings.Contains(p.Tests[0].Note, "7 条") || !p.Tests[0].Pass {
		t.Fatalf("predictions=%+v", p.Tests)
	}
	d := RulesDraft{Prepend: []RuleItem{ParseRule("DOMAIN,example.com,Proxy")}}
	if err := verifyRuleMatches(d, s, rules, &p); err != nil {
		t.Fatal(err)
	}
	if p.Tests[1].Uncertain || p.Tests[1].Note != "" {
		t.Fatal("counted rules after first match")
	}
}
