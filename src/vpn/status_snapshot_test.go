package vpn

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestOverviewSingleFlightTTLAndMutations(t *testing.T) {
	var calls atomic.Int32
	var mode atomic.Value
	mode.Store("rule")
	started := make(chan struct{})
	release := make(chan struct{})
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			var change map[string]string
			if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
				t.Error(err)
			}
			mode.Store(change["mode"])
			return
		}
		if r.Method != http.MethodGet {
			return
		}
		if calls.Add(1) == 4 {
			close(started)
		}
		select {
		case <-release:
		case <-time.After(time.Second):
			t.Error("overview probe was never released")
		}
		switch r.URL.Path {
		case "/configs":
			fmt.Fprintf(w, `{"mode":%q,"mixed-port":7890}`, mode.Load())
		case "/version":
			io.WriteString(w, `{"version":"fixture"}`)
		case "/connections":
			io.WriteString(w, `{"uploadTotal":10,"downloadTotal":20,"connections":[{"metadata":{"host":"a"}},{}]}`)
		case "/proxies":
			io.WriteString(w, `{"proxies":{}}`)
		default:
			t.Errorf("unexpected probe %s", r.URL.Path)
		}
	})
	m, _ := setupClashDir(t, socket)
	m.BackupDir = t.TempDir()

	status := make(chan Status, 1)
	health := make(chan HealthReport, 1)
	go func() { status <- m.ReadStatus() }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("status did not dispatch four concurrent requests")
	}
	go func() { health <- m.CheckHealth() }()
	select {
	case report := <-health:
		t.Fatalf("health returned before the shared probe finished: %+v", report)
	case <-time.After(25 * time.Millisecond):
		if calls.Load() != 4 {
			t.Errorf("parallel health started a second probe: requests=%d", calls.Load())
		}
	}
	close(release)
	s, h := <-status, <-health
	if s.Mode != "rule" || s.Connections != 2 || s.SessionUpload != 10 || s.SessionDownload != 20 || h.Overall == "error" || calls.Load() != 4 {
		t.Fatalf("status=%+v health=%+v core requests=%d", s, h, calls.Load())
	}
	if s := m.ReadStatus(); s.Mode != "rule" || calls.Load() != 4 {
		t.Fatalf("immediate repeat missed snapshot: %+v, calls=%d", s, calls.Load())
	}

	if err := m.SetMode("direct"); err != nil {
		t.Fatal(err)
	}
	if s := m.ReadStatus(); s.Mode != "direct" || calls.Load() != 8 {
		t.Fatalf("mode write did not refresh snapshot: %+v, calls=%d", s, calls.Load())
	}
	for i, change := range []func() error{
		func() error { return m.SelectNode("Proxy", "Node") },
		func() error { return m.CloseConnections("connection-id") },
		m.FlushFakeIP,
		func() error { return m.WriteConfigFile("dns_config.yaml", "enable: true\n") },
		func() error { return m.WriteProfile("sub.yaml", testSubFile) },
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		want := int32(12 + 4*i)
		if s := m.ReadStatus(); !s.CoreOnline || calls.Load() != want {
			t.Fatalf("mutation %d: %+v, requests=%d want=%d", i, s, calls.Load(), want)
		}
	}

	backup, err := m.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	assertFresh := func(expected int32) {
		t.Helper()
		if s := m.ReadStatus(); !s.CoreOnline || calls.Load() != expected {
			t.Fatalf("expected fresh snapshot with %d calls, got %+v, calls=%d", expected, s, calls.Load())
		}
	}
	assertFresh(32)
	if _, err := m.ImportBackup(backup.Path); err != nil {
		t.Fatal(err)
	}
	assertFresh(36)
	if err := m.DeleteBackup(backup.Path); err != nil {
		t.Fatal(err)
	}
	assertFresh(40)
	ep, err := m.runtimeEndpoint()
	if err != nil || ep == nil {
		t.Fatalf("reload endpoint: %v", err)
	}
	if err := ep.reloadCore([]byte("mode: rule")); err != nil {
		t.Fatal(err)
	}
	assertFresh(44)

	mode.Store("global")
	ports, err := m.LiveProxyPorts()
	if err != nil || ports.Mixed != 7890 {
		t.Fatalf("forced refresh did not return live ports: %+v, %v", ports, err)
	}
	if s := m.ReadStatus(); s.Mode != "global" || calls.Load() != 48 {
		t.Fatalf("forced snapshot was not reused: %+v, calls=%d", s, calls.Load())
	}
	_ = m.CheckHealth()
	if calls.Load() != 48 {
		t.Fatalf("health did not reuse forced snapshot: calls=%d", calls.Load())
	}
	time.Sleep(statusSnapshotTTL)
	if s := m.ReadStatus(); !s.CoreOnline || calls.Load() != 52 {
		t.Fatalf("expired snapshot reused: %+v, calls=%d", s, calls.Load())
	}
}

func TestOverviewSnapshotConfigurationAndSocketIsolation(t *testing.T) {
	serve := func(version string, count *atomic.Int32) string {
		return serveFakeCore(t, func(w http.ResponseWriter, _ *http.Request) {
			count.Add(1)
			fmt.Fprintf(w, `{"version":%q}`, version)
		})
	}
	var first, second atomic.Int32
	s1, s2 := serve("first", &first), serve("second", &second)
	m, _ := setupClashDir(t, s1)
	if s := m.ReadStatus(); s.CoreVersion != "first" {
		t.Fatalf("first socket: %+v", s)
	}
	other, _ := setupClashDir(t, s1)
	if s := other.ReadStatus(); s.CoreVersion != "first" || first.Load() != 8 {
		t.Fatalf("different directory reused snapshot: %+v, calls=%d", s, first.Load())
	}
	// Switch the configured socket on disk and use production discovery.
	m.sockets = nil
	if err := m.WriteConfigFile("clash-verge.yaml", "external-controller-unix: "+s2+"\n"); err != nil {
		t.Fatal(err)
	}
	if s := m.ReadStatus(); s.CoreVersion != "second" || second.Load() != 4 {
		t.Fatalf("different socket reused snapshot: %+v, calls=%d", s, second.Load())
	}
}

func TestOverviewMutationDetachesInFlightSnapshot(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var changed atomic.Bool
	var configReads atomic.Int32
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			changed.Store(true)
			return
		}
		if r.URL.Path != "/configs" {
			io.WriteString(w, `{"version":"fixture"}`)
			return
		}
		mode := "rule"
		if changed.Load() {
			mode = "direct"
		}
		if configReads.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-time.After(2 * time.Second):
				t.Error("old probe was never released")
			}
		}
		fmt.Fprintf(w, `{"mode":%q}`, mode)
	})
	m, _ := setupClashDir(t, socket)
	older := make(chan Status, 1)
	go func() { older <- m.ReadStatus() }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("initial probe did not reach the core")
	}
	if err := m.SetMode("direct"); err != nil {
		t.Fatal(err)
	}
	if s := m.ReadStatus(); s.Mode != "direct" {
		t.Fatalf("after mutation attached to the old probe: %+v", s)
	}
	close(release)
	if s := <-older; s.Mode != "rule" {
		t.Fatalf("older read did not retain its own result: %+v", s)
	}
	if s := m.ReadStatus(); s.Mode != "direct" || configReads.Load() != 2 {
		t.Fatalf("old flight republished: %+v, config reads=%d", s, configReads.Load())
	}
}
