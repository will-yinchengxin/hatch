package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestParseRuleRoundTrip(t *testing.T) {
	cases := map[string]RuleItem{
		"DOMAIN-SUFFIX,a.com,DIRECT":           {Type: "DOMAIN-SUFFIX", Value: "a.com", Target: "DIRECT"},
		"IP-CIDR,1.2.3.4/32,DIRECT,no-resolve": {Type: "IP-CIDR", Value: "1.2.3.4/32", Target: "DIRECT", NoResolve: true},
		" DOMAIN , b.com , Proxy ":             {Type: "DOMAIN", Value: "b.com", Target: "Proxy"},
	}
	for in, want := range cases {
		got := ParseRule(in)
		if got != want {
			t.Fatalf("ParseRule(%q) = %+v, want %+v", in, got, want)
		}
	}
	for _, raw := range []string{"AND,((DOMAIN,a.com),(NETWORK,UDP)),REJECT", "MATCH,Proxy", "DOMAIN,a.com,DIRECT,extra"} {
		got := ParseRule(raw)
		if got.Raw == "" || got.String() != canonicalRule(raw) {
			t.Fatalf("complex rule %q should stay raw, got %+v", raw, got)
		}
	}
	if ParseRule("IP-CIDR,1.2.3.4/32,DIRECT,no-resolve").String() != "IP-CIDR,1.2.3.4/32,DIRECT,no-resolve" {
		t.Fatal("no-resolve lost on format")
	}
}

func TestNormalizeRule(t *testing.T) {
	ok := []struct {
		in   RuleItem
		want string
	}{
		{RuleItem{Type: "DOMAIN-SUFFIX", Value: "https://www.Example.com:8443/path?q=1", Target: "DIRECT"}, "DOMAIN-SUFFIX,www.example.com,DIRECT"},
		{RuleItem{Type: "DOMAIN-SUFFIX", Value: "*.example.com", Target: "DIRECT"}, "DOMAIN-SUFFIX,example.com,DIRECT"},
		{RuleItem{Type: "IP-CIDR", Value: "10.1.2.3", Target: "DIRECT", NoResolve: true}, "IP-CIDR,10.1.2.3/32,DIRECT,no-resolve"},
		{RuleItem{Type: "IP-CIDR", Value: "2001:db8::1", Target: "DIRECT"}, "IP-CIDR6,2001:db8::1/128,DIRECT"},
		{RuleItem{Type: "IP-CIDR", Value: "172.19.0.0/12", Target: "DIRECT"}, "IP-CIDR,172.19.0.0/12,DIRECT"},
		{RuleItem{Type: "DOMAIN", Value: "172.16.0.9", Target: "DIRECT"}, "IP-CIDR,172.16.0.9/32,DIRECT,no-resolve"},
		{RuleItem{Type: "GEOIP", Value: "cn", Target: "DIRECT", NoResolve: true}, "GEOIP,CN,DIRECT,no-resolve"},
		{RuleItem{Type: "DOMAIN-KEYWORD", Value: "Google", Target: "P", NoResolve: true}, "DOMAIN-KEYWORD,google,P"},
		{RuleItem{Raw: "AND,((DOMAIN,a.com),(NETWORK,UDP)),REJECT"}, "AND,((DOMAIN,a.com),(NETWORK,UDP)),REJECT"},
		{RuleItem{Raw: "domain-suffix, x.com ,DIRECT"}, "DOMAIN-SUFFIX,x.com,DIRECT"},
	}
	for _, c := range ok {
		got, err := normalizeRule(c.in)
		if err != nil || got.String() != c.want {
			t.Fatalf("normalizeRule(%+v) = %q, %v; want %q", c.in, got.String(), err, c.want)
		}
	}
	bad := []RuleItem{
		{Type: "DOMAIN-SUFFIX", Value: "", Target: "DIRECT"},
		{Type: "DOMAIN-SUFFIX", Value: "a.com", Target: ""},
		{Type: "IP-CIDR", Value: "1.2.3", Target: "DIRECT"},
		{Type: "DST-PORT", Value: "abc", Target: "DIRECT"},
		{Type: "NOPE", Value: "x", Target: "DIRECT"},
		{Type: "DOMAIN", Value: "a b.com", Target: "DIRECT"},
		{Raw: "justone"},
	}
	for _, r := range bad {
		if _, err := normalizeRule(r); err == nil {
			t.Fatalf("expected error for %+v", r)
		}
	}
}

func TestParseRuleLines(t *testing.T) {
	got := ParseRuleLines("# comment\nhttps://foo.com/x\n10.0.0.1\n- DOMAIN,bar.com,REJECT # note\na.com, b.com\n", "Proxy")
	var strs []string
	for _, r := range got {
		strs = append(strs, r.String())
	}
	want := []string{"DOMAIN-SUFFIX,foo.com,Proxy", "IP-CIDR,10.0.0.1/32,Proxy,no-resolve", "DOMAIN,bar.com,REJECT"}
	if strings.Join(strs[:3], "|") != strings.Join(want, "|") {
		t.Fatalf("got %v", strs)
	}
	// "a.com, b.com" contains a comma, so it is parsed as a (broken) raw rule, surfaced by validation.
	if len(strs) != 4 {
		t.Fatalf("got %d rules: %v", len(strs), strs)
	}
}

func TestMatchDomainPattern(t *testing.T) {
	cases := []struct {
		pat, host string
		want      bool
	}{
		{"+.a.com", "a.com", true}, {"+.a.com", "x.y.a.com", true}, {"+.a.com", "ba.com", false},
		{"*.a.com", "x.a.com", true}, {"*.a.com", "x.y.a.com", false}, {"*.a.com", "a.com", false},
		{".a.com", "x.y.a.com", true}, {".a.com", "a.com", false},
		{"time.*.com", "time.apple.com", true}, {"+.stun.*.*", "stun.l.google.com", false}, {"+.stun.*.*", "stun.qq.com", true},
		{"a.com", "a.com", true}, {"a.com", "b.a.com", false},
	}
	for _, c := range cases {
		if got := matchDomainPattern(c.pat, c.host); got != c.want {
			t.Fatalf("matchDomainPattern(%q,%q) = %v", c.pat, c.host, got)
		}
	}
}

func TestMatchRules(t *testing.T) {
	d := RulesDraft{
		Prepend:      []RuleItem{{Type: "DOMAIN-SUFFIX", Value: "corp.com", Target: "DIRECT"}, {Type: "IP-CIDR", Value: "172.16.0.0/12", Target: "DIRECT", NoResolve: true}},
		Hosts:        []HostEntry{{Domain: "*.lab.io", Value: "172.16.1.5"}},
		FakeIPFilter: []FakeIPEntry{{Value: "+.corp.com"}},
		DNSPolicy:    []DNSPolicyEntry{{Domain: "+.corp.com", Server: "10.0.0.53"}},
	}
	middle := []string{"GEOSITE,openai,Proxy", "DOMAIN-KEYWORD,google,Proxy", "GEOIP,CN,DIRECT", "MATCH,Proxy"}

	r := matchRules("https://git.corp.com/x", d, middle)
	if !r.Matched || r.Source != "custom" || r.Position != 1 || r.Target != "DIRECT" || r.FakeIPBypass != "+.corp.com" || r.DNSServer != "10.0.0.53" || r.Port != "443" {
		t.Fatalf("corp: %+v", r)
	}
	r = matchRules("web.lab.io", d, middle)
	if !r.Matched || r.Rule != "IP-CIDR,172.16.0.0/12,DIRECT,no-resolve" || r.IP != "172.16.1.5" {
		t.Fatalf("hosts → ip rule: %+v", r)
	}
	r = matchRules("www.google.com", d, middle)
	if r.Source != "subscription" || r.Target != "Proxy" || r.UncertainCount != 1 || r.Uncertain[0] != "GEOSITE,openai,Proxy" {
		t.Fatalf("google: %+v", r)
	}
	r = matchRules("example.org", d, middle)
	if r.Rule != "MATCH,Proxy" || r.UncertainCount != 2 {
		t.Fatalf("fallback: %+v", r)
	}
}

// ─── End-to-end save against a fake Clash Verge dir ──────────────────────────

const testRulesFile = `# Profile Enhancement Rules Template for Clash Verge

prepend:
  - DOMAIN,old.com,DIRECT

append: []

delete:
  - DOMAIN-KEYWORD,ads,REJECT
`

const testMergeFile = `# Profile Enhancement Merge Template for Clash Verge

profile:
  store-selected: true
hosts:
  old.com: 1.1.1.1
`

const testSubFile = `proxies:
  - {name: 美国 01, type: ss}
  - {name: 美国 02, type: ss}
  - {name: 香港 01, type: ss}
proxy-groups:
  - {name: Proxy, type: select, proxies: [美国 01, 美国 02, 香港 01]}
dns:
  enhanced-mode: fake-ip
  fake-ip-filter:
    - '*.lan'
    - '+.stun.*.*'
rules:
  - GEOIP,CN,DIRECT
  - MATCH,Proxy
`

func setupClashDir(t *testing.T, socket string) (Manager, string) {
	t.Helper()
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "profiles"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "profiles.yaml"), []byte(`current: SUB
items:
- {uid: RULES, type: rules, file: rules.yaml}
- {uid: MERGE, type: merge, file: merge.yaml}
- {uid: Merge, type: merge, file: GlobalMerge.yaml}
- uid: SUB
  type: remote
  name: 测试订阅
  file: sub.yaml
  url: https://sub.example.com/api?token=secret
  extra: {upload: 1, download: 2, total: 10, expire: 1900000000}
  option: {update_interval: 1440, merge: MERGE, rules: RULES}
`), 0o644))
	must(os.WriteFile(filepath.Join(dir, "profiles", "rules.yaml"), []byte(testRulesFile), 0o644))
	must(os.WriteFile(filepath.Join(dir, "profiles", "merge.yaml"), []byte(testMergeFile), 0o644))
	must(os.WriteFile(filepath.Join(dir, "profiles", "GlobalMerge.yaml"), []byte("profile:\n  store-selected: true\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "profiles", "sub.yaml"), []byte(testSubFile), 0o644))
	runtime := `# Generated by Clash Verge
external-controller-unix: ` + socket + `
hosts:
  old.com: 1.1.1.1
dns:
  enhanced-mode: fake-ip
  fake-ip-filter: ['*.lan', '+.stun.*.*']
proxy-groups:
  - {name: Proxy, type: select, proxies: [DIRECT]}
rules:
  - DOMAIN,old.com,DIRECT
  - GEOIP,CN,DIRECT
  - MATCH,Proxy
`
	must(os.WriteFile(filepath.Join(dir, "clash-verge.yaml"), []byte(runtime), 0o644))
	return Manager{AppDir: dir, sockets: []string{socket}, skipCoreCheck: true}, dir
}

func TestReadRules(t *testing.T) {
	m, _ := setupClashDir(t, "/nonexistent/hatch-test.sock")
	st, err := m.ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Draft.Prepend) != 1 || st.Draft.Prepend[0].Value != "old.com" || st.DeleteCount != 1 {
		t.Fatalf("prepend: %+v", st)
	}
	if st.FakeIPOverridden || len(st.Draft.FakeIPFilter) != 2 || st.SubscriptionRuleCount != 2 || !st.SubscriptionEndsMatch {
		t.Fatalf("fake-ip/sub: %+v", st)
	}
	if len(st.Groups) != 1 || st.Groups[0] != "Proxy" || st.ProfileName != "测试订阅" || st.CoreReachable {
		t.Fatalf("meta: %+v", st)
	}
}

func TestSaveRulesOffline(t *testing.T) {
	m, dir := setupClashDir(t, "/nonexistent/hatch-test.sock")
	st, _ := m.ReadRules()
	d := st.Draft
	d.Prepend = append(d.Prepend, RuleItem{Type: "DOMAIN-SUFFIX", Value: "https://new.com/", Target: "Proxy", Note: "新加的"})
	d.Hosts = []HostEntry{{Domain: "*.lab.io", Value: "10.0.0.5"}}
	d.FakeIPFilter = append(d.FakeIPFilter, FakeIPEntry{Value: "+.lab.io", Note: "内网"})
	d.DNSPolicy = []DNSPolicyEntry{{Domain: "+.lab.io", Server: "10.0.0.53, 10.0.0.54"}}

	res, err := m.SaveRules(d)
	if err != nil || !res.Saved || res.Applied {
		t.Fatalf("save: %+v %v", res, err)
	}
	rules, _ := os.ReadFile(filepath.Join(dir, "profiles", "rules.yaml"))
	if !strings.Contains(string(rules), "DOMAIN-SUFFIX,new.com,Proxy # 新加的") || !strings.Contains(string(rules), "DOMAIN-KEYWORD,ads,REJECT") ||
		!strings.Contains(string(rules), "# Profile Enhancement Rules Template") {
		t.Fatalf("rules file:\n%s", rules)
	}
	merge, _ := os.ReadFile(filepath.Join(dir, "profiles", "merge.yaml"))
	var mm map[string]interface{}
	if err := yaml.Unmarshal(merge, &mm); err != nil {
		t.Fatal(err)
	}
	if mm["profile"] == nil || mm["hosts"].(map[string]interface{})["*.lab.io"] != "10.0.0.5" {
		t.Fatalf("merge file:\n%s", merge)
	}
	dns := mm["dns"].(map[string]interface{})
	if len(dns["fake-ip-filter"].([]interface{})) != 3 || len(dns["nameserver-policy"].(map[string]interface{})["+.lab.io"].([]interface{})) != 2 {
		t.Fatalf("merge dns:\n%s", merge)
	}
	// Offline: generated runtime is left for Clash Verge to regenerate.
	runtime, _ := os.ReadFile(filepath.Join(dir, "clash-verge.yaml"))
	if strings.Contains(string(runtime), "new.com") {
		t.Fatal("runtime should not change when core is unreachable")
	}

	// Reload round-trip: state reflects the save; restoring the subscription list drops the override.
	st, _ = m.ReadRules()
	if !st.FakeIPOverridden || len(st.Draft.Prepend) != 2 || st.Draft.Prepend[1].Note != "新加的" {
		t.Fatalf("reloaded: %+v", st)
	}
	d = st.Draft
	d.FakeIPFilter = []FakeIPEntry{{Value: "*.lan"}, {Value: "+.stun.*.*"}}
	if _, err := m.SaveRules(d); err != nil {
		t.Fatal(err)
	}
	merge, _ = os.ReadFile(filepath.Join(dir, "profiles", "merge.yaml"))
	if strings.Contains(string(merge), "fake-ip-filter") {
		t.Fatalf("fake-ip override should be removed:\n%s", merge)
	}
}

func TestSaveRulesValidation(t *testing.T) {
	m, dir := setupClashDir(t, "/nonexistent/hatch-test.sock")
	before, _ := os.ReadFile(filepath.Join(dir, "profiles", "rules.yaml"))
	res, err := m.SaveRules(RulesDraft{Prepend: []RuleItem{{Type: "IP-CIDR", Value: "300.1.1.1", Target: "DIRECT"}}})
	if err != nil || res.Saved || len(res.Issues) != 1 || res.Issues[0].Section != "prepend" {
		t.Fatalf("expected issue: %+v %v", res, err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "profiles", "rules.yaml"))
	if string(before) != string(after) {
		t.Fatal("invalid draft must not write")
	}
}

// fakeCore serves PUT /configs on a unix socket and records the payload.
func fakeCore(t *testing.T, status int) (string, *string) {
	t.Helper()
	var got string
	sock := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/configs" {
			body, _ := io.ReadAll(r.Body)
			var req struct{ Payload string }
			_ = json.Unmarshal(body, &req)
			got = req.Payload
			w.WriteHeader(status)
			if status != http.StatusNoContent {
				_, _ = w.Write([]byte(`{"message":"rule parse error"}`))
			}
			return
		}
		_, _ = w.Write([]byte(`{"version":"test"}`))
	})
	return sock, &got
}

func TestSaveRulesHotReload(t *testing.T) {
	sock, payload := fakeCore(t, http.StatusNoContent)
	m, dir := setupClashDir(t, sock)
	st, _ := m.ReadRules()
	if !st.CoreReachable {
		t.Fatal("fake core should be reachable")
	}
	d := st.Draft
	d.Prepend = []RuleItem{{Type: "DOMAIN-SUFFIX", Value: "new.com", Target: "Proxy"}}
	d.Hosts = nil
	d.FakeIPFilter = []FakeIPEntry{{Value: "*.lan"}}
	res, err := m.SaveRules(d)
	if err != nil || !res.Applied {
		t.Fatalf("save: %+v %v", res, err)
	}
	var rt struct {
		Rules []string          `yaml:"rules"`
		Hosts map[string]string `yaml:"hosts"`
		DNS   struct {
			FakeIPFilter []string `yaml:"fake-ip-filter"`
		} `yaml:"dns"`
	}
	if err := yaml.Unmarshal([]byte(*payload), &rt); err != nil {
		t.Fatal(err)
	}
	if strings.Join(rt.Rules, "|") != "DOMAIN-SUFFIX,new.com,Proxy|GEOIP,CN,DIRECT|MATCH,Proxy" {
		t.Fatalf("runtime rules: %v", rt.Rules)
	}
	if len(rt.Hosts) != 0 || strings.Join(rt.DNS.FakeIPFilter, "|") != "*.lan" {
		t.Fatalf("runtime hosts/dns: %+v", rt)
	}
	disk, _ := os.ReadFile(filepath.Join(dir, "clash-verge.yaml"))
	if !strings.Contains(string(disk), "new.com") || !strings.Contains(string(disk), "# Generated by Clash Verge") {
		t.Fatalf("runtime file not synced:\n%s", disk)
	}
}

func TestSaveRulesCoreRejects(t *testing.T) {
	sock, _ := fakeCore(t, http.StatusBadRequest)
	m, dir := setupClashDir(t, sock)
	before, _ := os.ReadFile(filepath.Join(dir, "profiles", "rules.yaml"))
	st, _ := m.ReadRules()
	d := st.Draft
	d.Prepend = append(d.Prepend, RuleItem{Type: "GEOSITE", Value: "nope", Target: "Proxy"})
	_, err := m.SaveRules(d)
	if err == nil || !strings.Contains(err.Error(), "rule parse error") {
		t.Fatalf("expected core rejection, got %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "profiles", "rules.yaml"))
	if string(before) != string(after) {
		t.Fatal("rejected config must not be written")
	}
}

func TestSubscriptions(t *testing.T) {
	m, _ := setupClashDir(t, "/nonexistent/hatch-test.sock")
	v, err := m.Subscriptions()
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Subscriptions) != 1 {
		t.Fatalf("subs: %+v", v.Subscriptions)
	}
	s := v.Subscriptions[0]
	if s.URLHost != "sub.example.com" || !s.IsCurrent || s.NodeCount != 3 || s.RuleCount != 2 || !s.AutoUpdate {
		t.Fatalf("summary: %+v", s)
	}
	if len(s.Regions) != 2 || s.Regions[0].Name != "美国" || s.Regions[0].Count != 2 {
		t.Fatalf("regions: %+v", s.Regions)
	}
	if len(s.Enhancements) != 2 || !s.Enhancements[0].Customized || s.Enhancements[0].Summary != "前置 1 · 删除 1" {
		t.Fatalf("enhancements: %+v", s.Enhancements)
	}
	if len(v.Global) != 1 || !v.Global[0].Customized || len(v.Files) != 4 {
		t.Fatalf("global/files: %+v %+v", v.Global, v.Files)
	}
	if u, _ := m.SubscriptionURL("SUB"); !strings.Contains(u, "token=secret") {
		t.Fatal("url")
	}
}

func TestRuleSourcesAndCompensation(t *testing.T) {
	for _, name := range []string{"profiles/sub.yaml", "clash-verge.yaml", "verge.yaml"} {
		m, dir := setupClashDir(t, "/nonexistent/hatch-test.sock")
		if err := os.WriteFile(filepath.Join(dir, name), []byte("broken: ["), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.ReadRules(); err == nil {
			t.Fatal("ignored malformed", name)
		}
		if _, err := m.SaveRules(RulesDraft{}); err == nil {
			t.Fatal("saved malformed", name)
		}
	}
	root := t.TempDir()
	path := filepath.Join(root, "first")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := commitRules([]ruleWrite{{path: path, data: []byte("after")}, {path: filepath.Join(root, "absent", "runtime"), data: []byte("new")}}); err == nil {
		t.Fatal("runtime failure swallowed")
	}
	if b, _ := os.ReadFile(path); string(b) != "before" {
		t.Fatal("first write not rolled back")
	}
}

func TestRuleRuntimeFailureRestoresCore(t *testing.T) {
	var calls atomic.Int32
	var runtimePath atomic.Value
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			var req struct{ Payload string }
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			if calls.Add(1) == 1 {
				path := runtimePath.Load().(string)
				// Fail the runtime backup without changing the source identity.
				// Replacing the runtime with a dangling link is external drift.
				if err := os.Chmod(filepath.Dir(path), 0500); err != nil {
					t.Error(err)
				}
			} else if strings.Contains(req.Payload, "replacement.test") {
				t.Error("wrong rollback payload")
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	m, dir := setupClashDir(t, socket)
	runtimePath.Store(filepath.Join(dir, "clash-verge.yaml"))
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Error(err)
		}
	})
	st, err := m.ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	st.Draft.Prepend = []RuleItem{{Type: "DOMAIN", Value: "replacement.test", Target: "DIRECT"}}
	if res, err := m.SaveRules(st.Draft); err == nil || res.Saved || res.Applied || calls.Load() != 2 {
		t.Fatalf("expected core rollback: %+v %v %d", res, err, calls.Load())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "profiles", "rules.yaml")); string(b) != testRulesFile {
		t.Fatal("rules not restored")
	}
}

func TestVPNResponseLimit(t *testing.T) {
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		chunk := make([]byte, 1<<20)
		for range 33 {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	m := Manager{sockets: []string{socket}}
	if _, err := m.requestAPI("GET", "/test", nil, 15*time.Second); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("limit: %v", err)
	}
}

var endpointHosts = []string{"github.com", "api.anthropic.com", "api.openai.com", "www.google.com", "registry.npmjs.org", "pypi.org"}

func TestEndpointSnapshotMatchesSixAfterRemoval(t *testing.T) {
	m, dir := setupClashDir(t, filepath.Join(t.TempDir(), "unused.sock"))
	var snapshot ruleSnapshot
	st, err := m.readRules(&snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var want []RuleMatch
	for _, host := range endpointHosts {
		r, err := m.TestRule(host, st.Draft)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, r)
	}
	if err := os.Remove(filepath.Join(dir, "profiles", "sub.yaml")); err != nil {
		t.Fatal(err)
	}
	for i, host := range endpointHosts {
		got := snapshot.match(host)
		if !got.Matched || got.Rule != want[i].Rule || got.Target != want[i].Target || got.UncertainCount != want[i].UncertainCount {
			t.Fatalf("snapshot mismatch: %+v", got)
		}
	}
}

func BenchmarkVPNCheckEndpointsBatchMatch(b *testing.B) {
	d := RulesDraft{Prepend: []RuleItem{{Type: "DOMAIN", Value: "old.com", Target: "DIRECT"}}}
	snapshot := newRuleSnapshot(d, []string{"GEOIP,CN,DIRECT", "MATCH,Proxy"})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, host := range endpointHosts {
			if snapshot.match(host).Target != "Proxy" {
				b.Fatal("target")
			}
		}
	}
}

func TestSocketReuseAndReconnect(t *testing.T) {
	var fail atomic.Bool
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if fail.Swap(false) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing authorization")
		}
		_, _ = io.WriteString(w, "{}")
	})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "clash-verge.yaml"), []byte("secret: fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m := Manager{AppDir: dir, sockets: []string{socket}}
	var reused atomic.Bool
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
		if i.Reused {
			reused.Store(true)
		}
	}})
	for i := 0; i < 2; i++ {
		if _, err := m.requestContext(ctx, "GET", "/version", nil); err != nil {
			t.Fatal(err)
		}
	}
	if !reused.Load() {
		t.Fatal("no connection reuse")
	}
	first, err := m.coreEndpoint(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	first.client.CloseIdleConnections()
	fail.Store(true)
	if _, err := m.queryAPI("/version"); err != nil {
		t.Fatal(err)
	}
	if current, err := m.coreEndpoint(ctx, nil); err != nil || first == current {
		t.Fatal("failed connection not invalidated")
	}
}

func TestStatusConcurrentQueries(t *testing.T) {
	var count atomic.Int32
	ready := make(chan struct{})
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if count.Add(1) == 4 {
			close(ready)
		}
		select {
		case <-ready:
		case <-time.After(2 * time.Second):
			t.Error("serialized requests")
		}
		_, _ = io.WriteString(w, "{\"version\":\"fixture\",\"mode\":\"Rule\",\"connections\":[{}]}")
	})
	m := Manager{AppDir: t.TempDir(), sockets: []string{socket}}
	got := m.ReadStatus()
	if count.Load() != 4 || got.CoreVersion != "fixture" || got.Mode != "rule" || got.Connections != 1 {
		t.Fatalf("bad status %+v", got)
	}
}

func TestSocketTrustAndCredentialRotation(t *testing.T) {
	var calls atomic.Int32
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, r.Header.Get("Authorization"))
	})
	dir := t.TempDir()
	cfg := filepath.Join(dir, "clash-verge.yaml")
	write := func(secret string) {
		if err := os.WriteFile(cfg, []byte("secret: "+secret+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	alias := filepath.Join(filepath.Dir(socket), "alias")
	if err := os.Symlink(socket, alias); err != nil {
		t.Fatal(err)
	}
	m := Manager{AppDir: dir, sockets: []string{alias}}
	if _, err := m.queryAPI("/version"); err == nil || calls.Load() != 0 {
		t.Fatal("untrusted socket reached")
	}
	m.sockets = []string{socket}
	if b, err := m.queryAPI("/version"); err != nil || string(b) != "Bearer one" {
		t.Fatal(err)
	}
	old, err := m.coreEndpoint(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	write("two")
	if b, err := m.queryAPI("/version"); err != nil || string(b) != "Bearer two" {
		t.Fatal("stale secret", err)
	}
	if current, err := m.coreEndpoint(context.Background(), nil); err != nil || old == current {
		t.Fatal("stale endpoint", err)
	}
	if err := os.Chmod(filepath.Dir(socket), 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := m.queryAPI("/version"); err == nil || calls.Load() != 2 {
		t.Fatal("reused untrusted transport")
	}
}

func TestUntrustedSocketBlocksAPIAndReload(t *testing.T) {
	var calls atomic.Int32
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	alias := filepath.Join(filepath.Dir(socket), "alias")
	if err := os.Symlink(socket, alias); err != nil {
		t.Fatal(err)
	}
	m, dir := setupClashDir(t, alias)
	m.sockets = append(m.sockets, filepath.Join(dir, "missing.sock"))
	if ep, err := m.coreEndpoint(context.Background(), nil); ep != nil || !errors.Is(err, errUntrustedSocket) {
		t.Fatalf("unsafe discovery: %v %v", ep, err)
	}
	if _, err := m.queryAPI("/version"); !errors.Is(err, errUntrustedSocket) {
		t.Fatal(err)
	}
	doc, _, _, err := readRuntime(filepath.Join(dir, "clash-verge.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if applied, _, err := m.applyRuntime(doc); applied || !errors.Is(err, errUntrustedSocket) {
		t.Fatal("unsafe reload", applied, err)
	}
	if calls.Load() != 0 {
		t.Fatal("sent a request to an untrusted socket")
	}
}

func TestReloadUsesAuthenticatedPinnedEndpoint(t *testing.T) {
	var calls atomic.Int32
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing reload credentials")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	m, dir := setupClashDir(t, socket)
	if err := os.WriteFile(filepath.Join(dir, "clash-verge.yaml"), []byte("secret: fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ep, err := m.coreEndpoint(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ep.reloadCore([]byte("mode: rule")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(socket), 0777); err != nil {
		t.Fatal(err)
	}
	if err := ep.reloadCore([]byte("mode: global")); !errors.Is(err, errUntrustedSocket) || calls.Load() != 1 {
		t.Fatal("reused an unsafe connection", err)
	}
}
