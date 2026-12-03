package vpn

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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
