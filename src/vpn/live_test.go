package vpn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func serveFakeCore(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hatchvpn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	return socket
}

func TestTrustedSocketDir(t *testing.T) {
	euid := uint32(os.Geteuid())
	untrustedUID := euid + 1
	for _, dir := range []string{"/var/run", "/private/var/run"} {
		t.Run(dir[1:], func(t *testing.T) {
			for _, tc := range []struct {
				name     string
				isParent bool
				mode     os.FileMode
				uid, gid uint32
				want     bool
			}{
				{"daemon ancestor", false, 0775, 0, 1, true},
				{"wheel ancestor", false, 0775, 0, 0, true},
				{"direct parent", true, 0775, 0, 1, false},
				{"world writable", false, 0777, 0, 1, false},
				{"staff group", false, 0775, 0, 20, false},
				{"non-root owner", false, 0775, 501, 1, false},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if got := trustedSocketDir(dir, tc.isParent, tc.mode, tc.uid, tc.gid); got != tc.want {
						t.Fatalf("trustedSocketDir(%q, %t, %v, %d, %d) = %t, want %t", dir, tc.isParent, tc.mode, tc.uid, tc.gid, got, tc.want)
					}
				})
			}
		})
	}
	for _, tc := range []struct {
		name, dir string
		isParent  bool
		mode      os.FileMode
		uid       uint32
		want      bool
	}{
		{"private parent", "/var/tmp/sub", true, 0700, euid, true},
		{"sticky ancestor", "/tmp", false, os.ModeSticky | 0777, 0, true},
		{"sticky parent", "/tmp", true, os.ModeSticky | 0777, 0, false},
		{"other group-writable ancestor", "/Users/shared", false, 0775, 0, false},
		{"group-writable run lookalike", "/var/run-other", false, 0775, 0, false},
		{"untrusted owner", "/var/tmp/sub", true, 0700, untrustedUID, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := trustedSocketDir(tc.dir, tc.isParent, tc.mode, tc.uid, 1); got != tc.want {
				t.Fatalf("trustedSocketDir(%q, %t, %v, %d, 1) = %t, want %t", tc.dir, tc.isParent, tc.mode, tc.uid, got, tc.want)
			}
		})
	}
}

func TestCoreEndpointFallsBackAfterStaleSocket(t *testing.T) {
	fallback := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/version" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unexpected request to fallback core")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"version":"fixture"}`)
	})
	stale := filepath.Join(filepath.Dir(fallback), "stale.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: stale, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	conn, err := dialCore(ctx, stale, trustedSocket(stale))
	if conn != nil {
		conn.Close()
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("stale socket dial error = %v, want ECONNREFUSED", err)
	}

	dir := t.TempDir()
	config := "external-controller-unix: " + stale + "\nsecret: fixture\n"
	if err := os.WriteFile(filepath.Join(dir, "clash-verge.yaml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	// Use the production probe loop with temporary sockets for both candidates.
	m := Manager{AppDir: dir, sockets: []string{stale, fallback}}
	endpoint, err := m.coreEndpoint(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(endpoint.invalidate)
	if endpoint.key.socket != fallback {
		t.Fatalf("discovered socket = %q, want %q", endpoint.key.socket, fallback)
	}
	body, err := m.queryAPI("/version")
	if err != nil || string(body) != `{"version":"fixture"}` {
		t.Fatalf("GET /version via fallback = %s, %v", body, err)
	}
}

func TestSetModeReportsCoreRejection(t *testing.T) {
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/configs" || r.Method != http.MethodPatch {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	})
	m := Manager{sockets: []string{socket}}
	if err := m.SetMode("global"); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("expected core rejection, got %v", err)
	}
}

func TestLiveGroupsUsesSelectedMemberDelay(t *testing.T) {
	m := Manager{sockets: []string{serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/proxies" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"proxies":{
			"Proxy": {"type":"Selector","now":"自动选择","all":["DIRECT","REJECT","自动选择","未知子组","循环","Tokyo","Seoul"]},
			"DIRECT": {"type":"Direct","alive":true,"history":[{"delay":20}]},
			"REJECT": {"type":"Reject","alive":false,"history":[{"delay":0}]},
			"自动选择": {"type":"URLTest","now":"故障转移","all":["故障转移"],"alive":false},
			"故障转移": {"type":"Fallback","now":"Tokyo","all":["Tokyo"]},
			"未知子组": {"type":"LoadBalance","all":["Tokyo"],"history":[{"delay":0}]},
			"循环": {"type":"Selector","now":"循环","all":["循环"]},
			"Tokyo": {"type":"Shadowsocks","history":[{"delay":35},{"delay":42}]},
			"Seoul": {"type":"Shadowsocks","alive":false}
		}}`))
	})}}
	groups, err := m.LiveGroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range groups {
		if group.Name != "Proxy" {
			continue
		}
		want := []int{0, 0, 42, 0, 0, 42, -1}
		kinds := []string{"builtin", "builtin", "group", "group", "group", "node", "node"}
		if len(group.Nodes) != len(want) {
			t.Fatalf("got %d members, want %d", len(group.Nodes), len(want))
		}
		for i, node := range group.Nodes {
			if node.Delay != want[i] || node.Kind != kinds[i] {
				t.Errorf("%s = %s with delay %d, want %s with delay %d", node.Name, node.Kind, node.Delay, kinds[i], want[i])
			}
		}
		return
	}
	t.Fatal("Proxy group missing")
}

func TestNodeSelectionAndGroupDelayEscapeGroupSegment(t *testing.T) {
	const group = "日本/自动"
	const escapedGroup = "%E6%97%A5%E6%9C%AC%2F%E8%87%AA%E5%8A%A8"
	m := Manager{sockets: []string{serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.EscapedPath() == "/proxies/"+escapedGroup:
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["name"] != "东京" {
				t.Errorf("invalid selection payload: %v, %v", body, err)
			}
			if r.Header.Get("Content-Type") != "application/json" {
				t.Error("expected JSON request")
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/group/"+escapedGroup+"/delay":
			params := r.URL.Query()
			if params.Get("timeout") != "5000" || params.Get("url") != "https://www.gstatic.com/generate_204" {
				t.Errorf("incorrect group-delay query: %v", params)
			}
			_, _ = w.Write([]byte(`{"东京":46}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
			http.NotFound(w, r)
		}
	})}}
	if err := m.SelectNode(group, "东京"); err != nil {
		t.Fatal(err)
	}
	if delays, err := m.TestGroupDelay(group); err != nil || delays["东京"] != 46 {
		t.Fatalf("invalid delay response: %v, %v", delays, err)
	}
}

func TestLookupDNSDecodesCoreAnswers(t *testing.T) {
	m := Manager{sockets: []string{serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/dns/query" ||
			query.Get("name") != "example.test" || query.Get("type") != "A" {
			t.Errorf("unexpected DNS request %s %s", r.Method, r.RequestURI)
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"Status":0,"Answer":[{"name":"example.test.","type":1,"TTL":60,"data":"198.18.0.2"}]}`))
	})}}
	result, err := m.LookupDNS("example.test")
	if err != nil {
		t.Fatal(err)
	}
	want := DNSAnswer{Name: "example.test.", Type: 1, TTL: 60, Data: "198.18.0.2"}
	if result.Status != 0 || len(result.Answer) != 1 || result.Answer[0] != want {
		t.Fatalf("unexpected DNS result: %+v", result)
	}
}

func TestConnectionOperationsAndFakeIPFlush(t *testing.T) {
	m := Manager{sockets: []string{serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/connections":
			_, _ = w.Write([]byte(`{"connections":[{
				"id":"one","metadata":{"host":"example.test","sourceIP":"127.0.0.1","sourcePort":"12345","process":"curl"},
				"chains":["Tokyo","Proxy"],"rule":"Domain","rulePayload":"example.test","upload":12,"download":34
			}]}`))
		case r.Method == http.MethodDelete && r.URL.EscapedPath() == "/connections/one%2Ftwo":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/connections":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/cache/fakeip/flush":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
			http.NotFound(w, r)
		}
	})}}
	connections, err := m.Connections()
	if err != nil || len(connections) != 1 {
		t.Fatalf("unexpected snapshot: %+v, %v", connections, err)
	}
	c := connections[0]
	if c.ID != "one" || c.Metadata.Host != "example.test" || c.Metadata.SourceIP != "127.0.0.1" ||
		c.Metadata.SourcePort != "12345" || c.Metadata.Process != "curl" || c.RulePayload != "example.test" ||
		c.Upload != 12 || c.Download != 34 || strings.Join(c.Chains, ",") != "Tokyo,Proxy" {
		t.Fatalf("unexpected connection: %+v", c)
	}
	if err := m.CloseConnections("one/two"); err != nil {
		t.Fatal(err)
	}
	if err := m.CloseConnections(""); err != nil {
		t.Fatal(err)
	}
	if err := m.FlushFakeIP(); err != nil {
		t.Fatal(err)
	}
}
