package vpn

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"gopkg.in/yaml.v3"
)

func writeFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func readFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Include backup filenames and modification times to catch unnecessary writes.
func snapshotFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			files[path] = fmt.Sprintf("%d:%s", info.ModTime().UnixNano(), readFixture(t, path))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

func editedDraft(t *testing.T, m Manager) RulesDraft {
	t.Helper()
	st, err := m.ReadRules()
	if err != nil {
		t.Fatal(err)
	}
	if st.ProfileUID != "SUB" || st.ProfileUID != st.Draft.ProfileUID || len(st.SourceVersion) != 64 || st.SourceVersion != st.Draft.SourceVersion {
		t.Fatal("missing draft source identity")
	}
	st.Draft.Prepend = []RuleItem{ParseRule("DOMAIN,new.test,DIRECT")}
	return st.Draft
}

func TestOnlineBaselineRequired(t *testing.T) {
	for name, contents := range map[string]string{"missing": "", "empty": "", "comment": " # generated\n", "semantic-empty": "<<: {}", "only-mode": "mode: rule", "null": "null", "mapping": "{}", "sequence": "[foo]", "broken": "rules: [", "multiple": "mode: rule\n---\nport: 1", "duplicate": "port: 7890\nport: 0"} {
		t.Run(name, func(t *testing.T) {
			var puts atomic.Int32
			socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					puts.Add(1)
				}
				io.WriteString(w, `{"version":"fixture","mode":"global"}`)
			})
			m, dir := setupClashDir(t, socket)
			d := editedDraft(t, m)
			path := filepath.Join(dir, "clash-verge.yaml")
			if name == "missing" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			} else {
				writeFixture(t, path, contents)
			}
			before := snapshotFiles(t, dir)
			res, err := m.SaveRules(d)
			if err == nil || !strings.Contains(err.Error(), "clash-verge.yaml") || res.Applied || res.Saved {
				t.Fatalf("save=%+v err=%v", res, err)
			}
			if _, err := m.PreviewEnhanceEdit("rules.yaml", newRulesContent); err == nil || !strings.Contains(err.Error(), "clash-verge.yaml") {
				t.Fatalf("preview error=%v", err)
			}
			res, err = m.ApplyEnhanceEdit("rules.yaml", newRulesContent)
			if err == nil || !strings.Contains(err.Error(), "clash-verge.yaml") || res.Saved || res.Applied {
				t.Fatalf("enhance=%+v err=%v", res, err)
			}
			if puts.Load() != 0 || !reflect.DeepEqual(snapshotFiles(t, dir), before) {
				t.Fatal("modified core or files")
			}
		})
	}
}

const newRulesContent = "prepend: ['DOMAIN,new.test,DIRECT']\nappend: []\ndelete: ['DOMAIN-KEYWORD,ads,REJECT']\n"

func TestOfflineMissingRuntimeAndLegacyDraft(t *testing.T) {
	m, dir := setupClashDir(t, filepath.Join(t.TempDir(), "offline.sock"))
	path := filepath.Join(dir, "clash-verge.yaml")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	d := editedDraft(t, m)
	d.ProfileUID, d.SourceVersion = "", ""
	res, err := m.SaveRules(d)
	if err != nil || !res.Saved || res.Applied || !strings.Contains(readFixture(t, filepath.Join(dir, "profiles/rules.yaml")), "new.test") {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("offline save created runtime")
	}
}

func TestRuntimeInvariantGuards(t *testing.T) {
	for _, key := range []string{"mixed-port", "port", "socks-port", "proxies", "proxy-groups"} {
		t.Run(key, func(t *testing.T) {
			var puts atomic.Int32
			socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					puts.Add(1)
				}
				io.WriteString(w, `{"mode":"rule"}`)
			})
			m, dir := setupClashDir(t, socket)
			path := filepath.Join(dir, "clash-verge.yaml")
			writeFixture(t, path, readFixture(t, path)+"mixed-port: 7890\nport: 7891\nsocks-port: 7892\nproxies: [{name: A,type: ss}]\n")
			value := "0"
			if key == "proxies" || key == "proxy-groups" {
				value = "[]"
			}
			before := snapshotFiles(t, dir)
			res, err := m.ApplyEnhanceEdit("GlobalMerge.yaml", "profile: {store-selected: true}\n"+key+": "+value)
			if err == nil || !strings.Contains(err.Error(), key) || res.Saved || puts.Load() != 0 || !reflect.DeepEqual(before, snapshotFiles(t, dir)) {
				t.Fatalf("guard %s: %+v %v", key, res, err)
			}
		})
	}
}

func TestStaleDraftRejectedBeforeCoreAccess(t *testing.T) {
	for _, name := range []string{"profiles.yaml", "profiles/rules.yaml", "profiles/merge.yaml", "config.yaml", "relink"} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); io.WriteString(w, `{"version":"fixture"}`) })
			m, dir := setupClashDir(t, socket)
			d := editedDraft(t, m)
			want := errSourcesChanged
			path := filepath.Join(dir, name)
			switch name {
			case "profiles.yaml":
				writeFixture(t, path, strings.Replace(readFixture(t, path), "current: SUB", "current: NEW", 1)+"- {uid: NEW, type: remote, file: sub.yaml}\n")
				want = errProfileChanged
			case "relink":
				path = filepath.Join(dir, "profiles.yaml")
				writeFixture(t, path, strings.Replace(readFixture(t, path), "rules: RULES", "rules: OTHER", 1)+"- {uid: OTHER, type: rules, file: rules.yaml}\n")
			default:
				writeFixture(t, path, "broken: [")
			}
			before := snapshotFiles(t, dir)
			calls.Store(0)
			res, err := m.SaveRules(d)
			if !errors.Is(err, want) || res.Applied || res.Saved || calls.Load() != 0 || !reflect.DeepEqual(before, snapshotFiles(t, dir)) {
				t.Fatalf("stale draft: %+v %v calls=%d", res, err, calls.Load())
			}
		})
	}
}

func TestRulesLiveModeAndLayerDeltas(t *testing.T) {
	for _, mode := range []string{"global", "direct"} {
		t.Run(mode, func(t *testing.T) {
			payloads := make(chan string, 4)
			socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut && r.URL.Path == "/configs" {
					var req struct{ Payload string }
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					payloads <- req.Payload
					w.WriteHeader(204)
					return
				}
				if r.URL.Path == "/configs" {
					fmt.Fprintf(w, `{"mode":%q}`, strings.ToUpper(mode))
					return
				}
				io.WriteString(w, `{"version":"fixture"}`)
			})
			m, dir := setupClashDir(t, socket)
			path := filepath.Join(dir, "clash-verge.yaml")
			config := filepath.Join(dir, "config.yaml")
			merge := filepath.Join(dir, "profiles/merge.yaml")
			writeFixture(t, config, "tun: {route-exclude-address: [10.0.0.1]}\n")
			writeFixture(t, merge, testMergeFile+"dns: {fake-ip-filter: [old.test,keep.test]}\n")
			writeFixture(t, path, strings.Replace(readFixture(t, path), "['*.lan', '+.stun.*.*']", "[global.test,old.test,keep.test]", 1)+"mode: rule\ntun: {enable: true, route-exclude-address: [192.168.0.0/16]}\n")
			before := snapshotFiles(t, dir)
			save := func(d RulesDraft, fake, tun []string) {
				t.Helper()
				res, err := m.SaveRules(d)
				if err != nil || !res.Applied || !res.Saved || !slices.Contains(res.Warnings, appendWarning) {
					t.Fatalf("save=%+v err=%v", res, err)
				}
				if len(payloads) != 1 {
					t.Fatal("expected one reload")
				}
				payload := <-payloads
				if payload != readFixture(t, path) {
					t.Fatal("disk and live differ")
				}
				var rt struct {
					Mode string
					DNS  struct {
						Filter []string `yaml:"fake-ip-filter"`
					}
					TUN struct {
						Routes []string `yaml:"route-exclude-address"`
					}
				}
				if err := yaml.Unmarshal([]byte(payload), &rt); err != nil {
					t.Fatal(err)
				}
				if rt.Mode != mode || !slices.Equal(rt.DNS.Filter, fake) || !slices.Equal(rt.TUN.Routes, tun) {
					t.Fatalf("payload %+v", rt)
				}
			}
			d := editedDraft(t, m)
			d.Append = []RuleItem{ParseRule("DOMAIN,last.test,REJECT")}
			save(d, []string{"global.test", "old.test", "keep.test"}, []string{"192.168.0.0/16"})
			after := snapshotFiles(t, dir)
			for _, file := range []string{config, merge} {
				backups, _ := filepath.Glob(file + ".hatch-backup-*")
				if before[file] != after[file] || len(backups) > 0 {
					t.Fatal("unrelated write", file)
				}
			}
			state, err := m.ReadRules()
			if err != nil || !state.SubscriptionEndsMatch || !state.HasCatchAll || !slices.Contains(state.Warnings, appendWarning) {
				t.Fatalf("match warning: %v %v", state.Warnings, err)
			}
			d = state.Draft
			d.FakeIPFilter = []FakeIPEntry{{Value: "keep.test"}, {Value: "new.test"}}
			d.TunExclude = []TunEntry{{Value: "172.16.0.0/12"}}
			save(d, []string{"global.test", "keep.test", "new.test"}, []string{"172.16.0.0/12"})
			if !strings.Contains(readFixture(t, config), "172.16.0.0/12") {
				t.Fatal("TUN edit lost")
			}
			state, err = m.ReadRules()
			if err != nil {
				t.Fatal(err)
			}
			d = state.Draft
			d.FakeIPFilter = nil
			d.TunExclude = nil
			save(d, []string{"global.test", "*.lan", "+.stun.*.*"}, nil)
		})
	}
}

func TestEnhanceOptimisticEdit(t *testing.T) {
	m, dir := setupClashDir(t, filepath.Join(t.TempDir(), "offline.sock"))
	file := "rules.yaml"
	info, err := m.EnhanceInfo(file)
	token := fmt.Sprintf("%q %q %q %q %q %q true %x %q true %x", filepath.Join(dir, "profiles", file), "RULES", "rules", "SUB", "SUB", "current", sha256.Sum256([]byte(testRulesFile)), "sub.yaml", sha256.Sum256([]byte(testSubFile)))
	if err != nil || info.ContentHash != fmt.Sprintf("%x", sha256.Sum256([]byte(token))) {
		t.Fatalf("info=%+v err=%v", info, err)
	}
	p, err := m.PreviewEnhanceEdit(file, newRulesContent)
	if err != nil || info.ContentHash != p.ContentHash || p.ProfileUID != "SUB" {
		t.Fatalf("preview=%+v err=%v", p, err)
	}
	edit := EnhanceEditRequest{File: file, Content: p.Content, ProfileUID: "NEW", ExpectedHash: p.ContentHash}
	if _, err := m.ApplyEnhanceEditChecked(edit); !errors.Is(err, errEnhanceChanged) {
		t.Fatal(err)
	}
	edit.ProfileUID = p.ProfileUID
	path := filepath.Join(dir, "profiles", file)
	writeFixture(t, path, testRulesFile+"# external\n")
	before := snapshotFiles(t, dir)
	if _, err := m.ApplyEnhanceEditChecked(edit); !errors.Is(err, errEnhanceChanged) || !reflect.DeepEqual(before, snapshotFiles(t, dir)) {
		t.Fatal("stale preview overwrote external edit", err)
	}
	info, err = m.EnhanceInfo(file)
	if err != nil {
		t.Fatal(err)
	}
	edit.ExpectedHash = info.ContentHash
	if res, err := m.ApplyEnhanceEditChecked(edit); err != nil || !res.Saved || readFixture(t, path) != newRulesContent {
		t.Fatalf("checked save: %+v %v", res, err)
	}
}

func TestEnhanceDiskFailureRestoresCore(t *testing.T) {
	for _, name := range []string{"profiles/rules.yaml", "clash-verge.yaml"} {
		t.Run(name, func(t *testing.T) {
			var target atomic.Value
			var calls atomic.Int32
			socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					io.WriteString(w, `{"mode":"global"}`)
					return
				}
				var req struct{ Payload string }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				first := calls.Add(1) == 1
				if strings.Contains(req.Payload, "new.test") != first || !strings.Contains(req.Payload, "mode: global") || (!first && !strings.Contains(req.Payload, "old.com")) {
					t.Error("incorrect forward or rollback payload")
				}
				if first {
					if err := os.Chmod(target.Load().(string), 0500); err != nil {
						t.Error(err)
					}
				}
				w.WriteHeader(204)
			})
			m, dir := setupClashDir(t, socket)
			blocked := filepath.Dir(filepath.Join(dir, name))
			target.Store(blocked)
			t.Cleanup(func() {
				if err := os.Chmod(blocked, 0700); err != nil {
					t.Error(err)
				}
			})
			res, err := m.ApplyEnhanceEdit("rules.yaml", newRulesContent)
			if err == nil || !strings.Contains(err.Error(), name) || res.Saved || res.Applied || calls.Load() != 2 {
				t.Fatalf("result=%+v err=%v puts=%d", res, err, calls.Load())
			}
			if readFixture(t, filepath.Join(dir, "profiles/rules.yaml")) != testRulesFile || strings.Contains(readFixture(t, filepath.Join(dir, "clash-verge.yaml")), "new.test") {
				t.Fatal("partial disk commit")
			}
		})
	}
}

func TestRuleReloadRechecksSourcesAndMode(t *testing.T) {
	for _, stage := range []string{"read-error", "before-put", "after-put"} {
		t.Run(stage, func(t *testing.T) {
			var source atomic.Value
			var puts atomic.Int32
			socket := serveFakeCore(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/configs" {
					io.WriteString(w, `{"version":"fixture"}`)
					return
				}
				if r.Method == http.MethodGet && stage == "read-error" {
					w.WriteHeader(502)
					return
				}
				mutate := r.Method == http.MethodGet && stage == "before-put"
				if r.Method == http.MethodPut {
					count := puts.Add(1)
					mutate = count == 1 && stage == "after-put"
				}
				if mutate {
					if err := os.WriteFile(source.Load().(string), []byte("# external edit\n"), 0600); err != nil {
						t.Error(err)
					}
				}
				io.WriteString(w, `{"mode":"global"}`)
			})
			m, dir := setupClashDir(t, socket)
			path := filepath.Join(dir, "profiles/rules.yaml")
			source.Store(path)
			draft := editedDraft(t, m)
			before := snapshotFiles(t, dir)
			res, err := m.SaveRules(draft)
			if err == nil || res.Saved || res.Applied {
				t.Fatalf("save=%+v err=%v", res, err)
			}
			if stage == "read-error" {
				if !strings.Contains(err.Error(), "502") || !reflect.DeepEqual(before, snapshotFiles(t, dir)) {
					t.Fatal("mode failure", err)
				}
			} else if !errors.Is(err, errSourcesChanged) || readFixture(t, path) != "# external edit\n" {
				t.Fatal("external edit lost", err)
			}
			var wantPuts int32
			if stage == "after-put" {
				wantPuts = 1
				if !errors.Is(err, errCommitConflict) || !strings.Contains(err.Error(), "手动重载") {
					t.Fatal("missing drift warning", err)
				}
			}
			if puts.Load() != wantPuts {
				t.Fatal("unexpected reload count", puts.Load())
			}
		})
	}
}

func TestRulesKeepExplicitEmptyMerge(t *testing.T) {
	sock, payload := fakeCore(t, http.StatusNoContent)
	m, dir := setupClashDir(t, sock)
	path := filepath.Join(dir, "profiles/merge.yaml")
	writeFixture(t, path, testMergeFile+"dns: {fake-ip-filter: []}\n")
	runtime := filepath.Join(dir, "clash-verge.yaml")
	writeFixture(t, runtime, strings.Replace(readFixture(t, runtime), "['*.lan', '+.stun.*.*']", "[global.test]", 1))
	before := snapshotFiles(t, dir)
	res, err := m.SaveRules(editedDraft(t, m))
	if err != nil || !res.Applied || snapshotFiles(t, dir)[path] != before[path] || !strings.Contains(*payload, "global.test") || strings.Contains(*payload, "*.lan") {
		t.Fatalf("unrelated merge mutation: %+v %v", res, err)
	}
}
