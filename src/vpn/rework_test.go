package vpn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRuntimeGuardAcrossEditors(t *testing.T) {
	for _, tc := range []struct{ name, live, base, key string }{
		{"missing-mixed", `{"mixed-port":7890}`, "rules: ['MATCH,DIRECT']", "mixed-port"},
		{"missing-http", `{"port":8080}`, "mixed-port: 7890", "port"},
		{"missing-socks", `{"socks-port":1080}`, "socks-port: 0", "socks-port"},
		{"wrong-port", `{"mixed-port":7890}`, "mixed-port: 7891", "mixed-port"},
		{"overflow", `{}`, "port: 65536", "port"},
		{"negative", `{}`, "socks-port: -1", "socks-port"},
		{"invalid-live", `{"port":65536}`, "port: 8080", "port"},
		{"empty-group", `{}`, "proxy-groups: [{}]", "proxy-groups"},
		{"null-group", `{}`, "proxy-groups: [null]", "proxy-groups"},
		{"blank-name", `{}`, "proxy-groups: [{name: '  '}]", "proxy-groups"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mutations atomic.Int32
			socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					mutations.Add(1)
				}
				io.WriteString(w, tc.live)
			})
			m, dir := setupClashDir(t, socket)
			draft := editedDraft(t, m)
			writeFixture(t, filepath.Join(dir, "clash-verge.yaml"), tc.base)
			before := snapshotFiles(t, dir)
			_, a := m.SaveRules(draft)
			_, b := m.PreviewEnhanceEdit("rules.yaml", newRulesContent)
			_, c := m.ApplyEnhanceEdit("rules.yaml", newRulesContent)
			for i, err := range []error{a, b, c} {
				if err == nil || !strings.Contains(err.Error(), tc.key) {
					t.Errorf("operation %d: %v", i, err)
				}
			}
			if mutations.Load() != 0 || !reflect.DeepEqual(before, snapshotFiles(t, dir)) {
				t.Fatal("invalid baseline changed core or disk")
			}
		})
	}
}

func TestRuntimeGuardCandidateAndBoundaries(t *testing.T) {
	var puts atomic.Int32
	socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			puts.Add(1)
		}
		io.WriteString(w, `{"mode":"global","port":1,"socks-port":65535}`)
	})
	m, dir := setupClashDir(t, socket)
	path := filepath.Join(dir, "clash-verge.yaml")
	writeFixture(t, path, readFixture(t, path)+"port: 1\nsocks-port: 65535\n")
	for _, change := range []string{"port: -1", "socks-port: 65536", "proxy-groups: [null]", "proxy-groups: [{}]"} {
		content := "profile: {store-selected: true}\n" + change
		key, _, _ := strings.Cut(change, ":")
		_, previewErr := m.PreviewEnhanceEdit("GlobalMerge.yaml", content)
		_, saveErr := m.ApplyEnhanceEdit("GlobalMerge.yaml", content)
		for _, err := range []error{previewErr, saveErr} {
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("unsafe %q: %v", change, err)
			}
		}
	}
	if puts.Load() != 0 {
		t.Fatal("unsafe candidate submitted")
	}
	if res, err := m.SaveRules(editedDraft(t, m)); err != nil || !res.Applied || puts.Load() != 1 {
		t.Fatal("valid boundary ports", res, err)
	}
}

func TestRuleVersionBindsSubscription(t *testing.T) {
	for _, change := range []string{"path", "contents"} {
		t.Run(change, func(t *testing.T) {
			var calls atomic.Int32
			sock := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); io.WriteString(w, `{}`) })
			m, dir := setupClashDir(t, sock)
			d := editedDraft(t, m)
			if change == "contents" {
				writeFixture(t, filepath.Join(dir, "profiles/sub.yaml"), strings.Replace(testSubFile, "*.lan", "*.external", 1))
			} else {
				writeFixture(t, filepath.Join(dir, "profiles/next.yaml"), testSubFile)
				path := filepath.Join(dir, "profiles.yaml")
				writeFixture(t, path, strings.Replace(readFixture(t, path), "file: sub.yaml", "file: next.yaml", 1))
			}
			before := snapshotFiles(t, dir)
			calls.Store(0)
			res, err := m.SaveRules(d)
			if !errors.Is(err, errSourcesChanged) || res.Saved || res.Applied || res.SourceVersion != "" || calls.Load() != 0 || !reflect.DeepEqual(before, snapshotFiles(t, dir)) {
				t.Fatalf("stale save %+v %v", res, err)
			}
		})
	}
}

func TestRulesSaveReturnsCommittedVersion(t *testing.T) {
	for _, online := range []bool{false, true} {
		t.Run(fmt.Sprintf("online=%v", online), func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "offline.sock")
			if online {
				socket, _ = fakeCore(t, http.StatusNoContent)
			}
			m, _ := setupClashDir(t, socket)
			st, err := m.ReadRules()
			if err != nil {
				t.Fatal(err)
			}
			d := st.Draft
			for i := 0; i < 3; i++ {
				switch i {
				case 1:
					d.Prepend = []RuleItem{ParseRule("DOMAIN,new.test,DIRECT")}
					d.Hosts = nil
					d.TunExclude = []TunEntry{{Value: "10.0.0.0/8"}}
				case 2:
					d.Prepend = nil
				}
				res, err := m.SaveRules(d)
				if err != nil || !res.Saved || res.Applied != (i > 0 && online) || len(res.SourceVersion) != 64 || (res.SourceVersion == d.SourceVersion) != (i == 0) {
					t.Fatalf("save %d: %+v %v", i, res, err)
				}
				check, err := m.ReadRules()
				if err != nil || res.SourceVersion != check.SourceVersion {
					t.Fatalf("wrong token: %s %s %v", res.SourceVersion, check.SourceVersion, err)
				}
				d.SourceVersion = res.SourceVersion
			}
		})
	}
}

func TestEnhancementTokenBindsAssociation(t *testing.T) {
	for _, change := range []string{"uid", "kind", "scope", "current", "owner", "empty", "whitespace"} {
		t.Run(change, func(t *testing.T) {
			m, dir := setupClashDir(t, filepath.Join(t.TempDir(), "offline.sock"))
			path := filepath.Join(dir, "profiles.yaml")
			meta := readFixture(t, path)
			if change == "owner" {
				meta = strings.Replace(meta, "rules: RULES", "rules: NONE", 1) + "- {uid: OTHER, type: remote, file: sub.yaml, option: {rules: RULES}}\n"
				writeFixture(t, path, meta)
			}
			p, err := m.PreviewEnhanceEdit("rules.yaml", newRulesContent)
			if err != nil {
				t.Fatal(err)
			}
			edit := EnhanceEditRequest{File: p.File, Content: p.Content, ExpectedHash: p.ContentHash}
			switch change {
			case "uid":
				meta = strings.ReplaceAll(meta, "RULES", "RULES2")
			case "kind":
				meta = strings.Replace(meta, "type: rules", "type: merge", 1)
			case "scope":
				meta = strings.Replace(meta, "rules: RULES", "rules: NONE", 1)
			case "current":
				meta = strings.Replace(meta, "current: SUB", "current: NEW", 1) + "- {uid: NEW, type: remote, file: sub.yaml}\n"
			case "owner":
				meta = strings.Replace(meta, "uid: OTHER", "uid: NEXT", 1)
			case "empty":
				edit.ExpectedHash = ""
			case "whitespace":
				edit.ExpectedHash = " \t"
			}
			writeFixture(t, path, meta)
			before := snapshotFiles(t, dir)
			res, err := m.ApplyEnhanceEditChecked(edit)
			if err == nil || res.Saved || !reflect.DeepEqual(before, snapshotFiles(t, dir)) {
				t.Fatal("stale or empty token accepted", res, err)
			}
			if strings.TrimSpace(edit.ExpectedHash) == "" {
				if !strings.Contains(err.Error(), "expectedHash") {
					t.Fatal(err)
				}
				if legacy, err := m.ApplyEnhanceEdit(edit.File, edit.Content); err != nil || !legacy.Saved {
					t.Fatal("legacy apply", legacy, err)
				}
			} else if !errors.Is(err, errEnhanceChanged) {
				t.Fatal(err)
			}
		})
	}
}

func TestExplicitInstanceIsolation(t *testing.T) {
	dir := t.TempDir()
	m := Manager{AppDir: filepath.Join(dir, "missing")}
	if m.httpPort() != 0 {
		t.Fatal("invalid instance selected a proxy")
	}
	if ip := m.CurrentIP(); ip.Error == "" || ip.Source != "" || ip.IP != "" || !strings.Contains(ip.Error, m.AppDir) {
		t.Fatalf("unknown proxy: %+v", ip)
	}
	m.AppDir = dir
	missing := filepath.Join(dir, "missing.sock")
	if len(m.socketCandidates("")) != 0 || !slices.Equal(m.socketCandidates(missing), []string{missing}) {
		t.Fatal("explicit instance probes system sockets")
	}
	if len((Manager{}).socketCandidates("")) == 0 {
		t.Fatal("automatic discovery lost")
	}
	writeFixture(t, filepath.Join(dir, "clash-verge.yaml"), "external-controller-unix: "+missing+"\n")
	if ep, err := m.coreEndpoint(context.Background(), nil); ep != nil || !errors.Is(err, errCoreUnreachable) {
		t.Fatal("missing explicit socket", ep, err)
	}
}

func TestSwitchFollowupNeverCrossesControllers(t *testing.T) {
	for _, change := range []string{"mode-config", "node-config", "mode-socket", "node-socket"} {
		t.Run(change, func(t *testing.T) {
			var switched, unexpected atomic.Int32
			second := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) { unexpected.Add(1); w.WriteHeader(204) })
			var path, original atomic.Value
			first := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "DELETE" {
					unexpected.Add(1)
					return
				}
				switched.Add(1)
				if strings.HasSuffix(change, "config") {
					err := os.WriteFile(path.Load().(string), []byte("external-controller-unix: "+second+"\n"), 0600)
					if err != nil {
						t.Error(err)
					}
				} else {
					// Replace the directory entry while the existing HTTP connection stays open.
					if err := os.Rename(second, original.Load().(string)); err != nil {
						t.Error(err)
					}
				}
				w.WriteHeader(204)
			})
			m, dir := setupClashDir(t, first)
			m.sockets = nil
			original.Store(first)
			path.Store(filepath.Join(dir, "clash-verge.yaml"))
			writeFixture(t, filepath.Join(dir, "verge.yaml"), "auto_close_connection: true")
			var err error
			if strings.HasPrefix(change, "mode") {
				err = m.SetMode("direct")
			} else {
				err = m.SelectNode("Proxy", "Tokyo")
			}
			if err != nil || switched.Load() != 1 || unexpected.Load() != 0 {
				t.Fatalf("switches=%d unexpected=%d err=%v", switched.Load(), unexpected.Load(), err)
			}
		})
	}
}

func TestExternalDriftNeverRestoresStaleRuntime(t *testing.T) {
	for _, tc := range []struct {
		name, stage, file string
		enhance           bool
	}{
		{"subscription-before", "GET", "profiles/sub.yaml", false},
		{"subscription-after", "PUT", "profiles/sub.yaml", false},
		{"switch-after", "PUT", "profiles.yaml", false},
		{"runtime-after", "PUT", "clash-verge.yaml", false},
		{"dangling-runtime", "PUT", "clash-verge.yaml", false},
		{"enhance-switch", "PUT", "profiles.yaml", true},
		{"enhance-runtime", "PUT", "clash-verge.yaml", true},
		{"enhance-subscription", "PUT", "profiles/sub.yaml", true},
		{"enhance-file", "PUT", "profiles/rules.yaml", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var target, contents atomic.Value
			var puts atomic.Int32
			sock := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/configs" {
					io.WriteString(w, `{"version":"fixture"}`)
					return
				}
				if r.Method == "PUT" {
					puts.Add(1)
				}
				if r.Method == tc.stage {
					path := target.Load().(string)
					if tc.name == "dangling-runtime" {
						if err := os.Remove(path); err != nil {
							t.Error(err)
						}
						if err := os.Symlink("missing", path); err != nil {
							t.Error(err)
						}
					} else if err := os.WriteFile(path, []byte(contents.Load().(string)), 0600); err != nil {
						t.Error(err)
					}
				}
				io.WriteString(w, `{"mode":"global"}`)
			})
			m, dir := setupClashDir(t, sock)
			path := filepath.Join(dir, tc.file)
			target.Store(path)
			external := readFixture(t, path) + "# changed by Verge\n"
			if tc.file == "profiles.yaml" {
				external = strings.Replace(external, "current: SUB", "current: NEW", 1) + "- {uid: NEW, type: remote, file: sub.yaml}\n"
			}
			contents.Store(external)
			var res RulesSaveResult
			var err error
			if tc.enhance {
				res, err = m.ApplyEnhanceEdit("rules.yaml", newRulesContent)
			} else {
				res, err = m.SaveRules(editedDraft(t, m))
			}
			if err == nil || res.Saved || res.Applied || res.SourceVersion != "" {
				t.Fatalf("result=%+v err=%v", res, err)
			}
			if tc.stage == "GET" {
				if puts.Load() != 0 || !errors.Is(err, errSourcesChanged) {
					t.Fatalf("preflight: %d %v", puts.Load(), err)
				}
			} else if puts.Load() != 1 || !errors.Is(err, errCommitConflict) || !strings.Contains(err.Error(), "手动重载") {
				t.Fatalf("stale rollback: %d %v", puts.Load(), err)
			}
			if tc.name == "dangling-runtime" {
				if target, err := os.Readlink(path); err != nil || target != "missing" {
					t.Fatal("replaced symlink", target, err)
				}
			} else if readFixture(t, path) != external {
				t.Fatal("lost external state")
			}
			if tc.file != "profiles/rules.yaml" && readFixture(t, filepath.Join(dir, "profiles/rules.yaml")) != testRulesFile {
				t.Fatal("partial commit")
			}
		})
	}
}

func TestCommitRechecksAfterAllBackups(t *testing.T) {
	m, _ := setupClashDir(t, filepath.Join(t.TempDir(), "offline.sock"))
	ctx, err := m.currentEnhance()
	if err != nil {
		t.Fatal(err)
	}
	_, version, err := ctx.sources()
	if err != nil {
		t.Fatal(err)
	}
	writes := []ruleWrite{{path: ctx.rulesPath, data: []byte("prepend: []")}, {path: ctx.mergePath, data: []byte("hosts: {}")}}
	checked := false
	err = commitRulesChecked(writes, func() error {
		for _, w := range writes {
			if w.backup == "" || readFixture(t, w.path) != readFixture(t, w.backup) {
				t.Fatal("validation outside backup/replace boundary")
			}
		}
		checked = true
		writeFixture(t, ctx.subPath, testSubFile+"# new subscription\n")
		_, current, err := ctx.sources()
		if err != nil {
			return err
		}
		if current != version {
			return errSourcesChanged
		}
		return nil
	})
	if !checked || !errors.Is(err, errCommitConflict) || !errors.Is(err, errSourcesChanged) || readFixture(t, ctx.rulesPath) != testRulesFile || readFixture(t, ctx.mergePath) != testMergeFile {
		t.Fatal("replaced file after backup conflict", err)
	}
}

func TestOfflineEnhanceWithoutGeneratedRuntime(t *testing.T) {
	m, dir := setupClashDir(t, filepath.Join(t.TempDir(), "offline.sock"))
	runtime := filepath.Join(dir, "clash-verge.yaml")
	if err := os.Remove(runtime); err != nil {
		t.Fatal(err)
	}
	p, err := m.PreviewEnhanceEdit("rules.yaml", newRulesContent)
	if err != nil || p.Live {
		t.Fatal("offline preview", p, err)
	}
	res, err := m.ApplyEnhanceEditChecked(EnhanceEditRequest{File: p.File, Content: p.Content, ExpectedHash: p.ContentHash})
	if err != nil || !res.Saved || res.Applied || readFixture(t, filepath.Join(dir, "profiles/rules.yaml")) != newRulesContent {
		t.Fatal("offline apply", res, err)
	}
	if _, err := os.Stat(runtime); !os.IsNotExist(err) {
		t.Fatal("unexpected runtime creation", err)
	}
}
