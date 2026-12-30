package vpn

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ─── Current subscription + its enhancement files ────────────────────────────

type profileItem struct {
	UID      string `yaml:"uid"`
	Type     string `yaml:"type"`
	Name     string `yaml:"name"`
	File     string `yaml:"file"`
	URL      string `yaml:"url"`
	Updated  int64  `yaml:"updated"`
	Selected []struct {
		Name string `yaml:"name"`
		Now  string `yaml:"now"`
	} `yaml:"selected"`
	Extra struct {
		Upload   int64 `yaml:"upload"`
		Download int64 `yaml:"download"`
		Total    int64 `yaml:"total"`
		Expire   int64 `yaml:"expire"`
	} `yaml:"extra"`
	Option struct {
		UpdateInterval  int    `yaml:"update_interval"`
		AllowAutoUpdate *bool  `yaml:"allow_auto_update"`
		Merge           string `yaml:"merge"`
		Script          string `yaml:"script"`
		Rules           string `yaml:"rules"`
		Proxies         string `yaml:"proxies"`
		Groups          string `yaml:"groups"`
	} `yaml:"option"`
}

type profilesMeta struct {
	Current string        `yaml:"current"`
	Items   []profileItem `yaml:"items"`
}

func (p profilesMeta) find(uid string) (profileItem, bool) {
	for _, it := range p.Items {
		if it.UID == uid {
			return it, true
		}
	}
	return profileItem{}, false
}

func (m Manager) readProfilesMeta() (string, profilesMeta, error) {
	dir, err := m.DataDir()
	if err != nil {
		return "", profilesMeta{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "profiles.yaml"))
	if err != nil {
		return "", profilesMeta{}, fmt.Errorf("读取 profiles.yaml 失败: %w", err)
	}
	var meta profilesMeta
	if err := yaml.Unmarshal(data, &meta); err != nil {
		return "", profilesMeta{}, fmt.Errorf("解析 profiles.yaml 失败: %w", err)
	}
	return dir, meta, nil
}

// enhanceCtx locates the current subscription and its linked enhancement files.
type enhanceCtx struct {
	dir         string
	profile     profileItem
	subPath     string
	rulesPath   string // "" when the subscription has no rules enhancement
	mergePath   string
	runtimePath string
	clashPath   string // Clash Verge base config (config.yaml): TUN settings live here
}

func (m Manager) currentEnhance() (enhanceCtx, error) {
	return m.enhanceForProfile("")
}

func (m Manager) enhanceForProfile(expected string) (enhanceCtx, error) {
	dir, meta, err := m.readProfilesMeta()
	if err != nil {
		return enhanceCtx{}, err
	}
	if expected != "" && meta.Current != expected {
		return enhanceCtx{}, errProfileChanged
	}
	cur, ok := meta.find(meta.Current)
	if !ok || meta.Current == "" {
		return enhanceCtx{}, errors.New("当前没有激活的订阅，请先在 Clash Verge 中选择一个订阅")
	}
	if cur.File == "" || !safeProfilePath(cur.File) {
		return enhanceCtx{}, errors.New("当前订阅文件名无效")
	}
	ctx := enhanceCtx{
		dir:         dir,
		profile:     cur,
		subPath:     filepath.Join(dir, "profiles", cur.File),
		runtimePath: filepath.Join(dir, "clash-verge.yaml"),
		clashPath:   filepath.Join(dir, "config.yaml"),
	}
	resolve := func(uid string) string {
		if it, ok := meta.find(uid); uid != "" && ok && it.File != "" && safeProfilePath(it.File) {
			return filepath.Join(dir, "profiles", it.File)
		}
		return ""
	}
	ctx.rulesPath = resolve(cur.Option.Rules)
	ctx.mergePath = resolve(cur.Option.Merge)
	return ctx, nil
}

// enhanceFiles is what the two enhancement files currently say.
type enhanceFiles struct {
	sources                      map[string][]byte
	sub                          subscriptionInfo
	rulesDoc, mergeDoc, clashDoc *yaml.Node
	draft                        RulesDraft
	fakeIPSet                    bool // merge file sets dns.fake-ip-filter (replacing the subscription list)
	deleteCount                  int
}

func noteOf(n *yaml.Node) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(n.LineComment), "#"))
}

func scalarList(n *yaml.Node) []string {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.ScalarNode {
		if n.Value == "" {
			return nil
		}
		return []string{n.Value}
	}
	var out []string
	for _, c := range n.Content {
		if c.Kind == yaml.ScalarNode {
			out = append(out, c.Value)
		}
	}
	return out
}

var (
	errProfileChanged = errors.New("当前活跃订阅已切换，为避免覆盖新订阅已中止保存，请重新读取规则后再编辑")
	errSourcesChanged = errors.New("规则或配置文件已在外部被修改，请重新读取后再保存")
)

func (ctx enhanceCtx) sourcePaths() []string {
	return []string{ctx.rulesPath, ctx.mergePath, ctx.clashPath, ctx.subPath}
}

// Use the same bytes for parsing and hashing, including subscription defaults.
func (ctx enhanceCtx) sources() (map[string][]byte, string, error) {
	contents := make(map[string][]byte)
	for _, path := range ctx.sourcePaths() {
		data, err := readOptional(path)
		if err != nil {
			return nil, "", err
		}
		contents[path] = data
	}
	return contents, ctx.sourceVersion(contents), nil
}

func (ctx enhanceCtx) sourceVersion(contents map[string][]byte) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q %q %q", ctx.profile.UID, ctx.profile.Option.Rules, ctx.profile.Option.Merge)
	for _, path := range ctx.sourcePaths() {
		data := contents[path]
		fmt.Fprintf(h, " %q %t %d:", path, data != nil, len(data))
		h.Write(data)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func readEnhanceFiles(ctx enhanceCtx) (enhanceFiles, error) {
	return ctx.readFiles("")
}

func (ctx enhanceCtx) readFiles(expected string) (enhanceFiles, error) {
	ef := enhanceFiles{draft: RulesDraft{
		Prepend: []RuleItem{}, Append: []RuleItem{}, Hosts: []HostEntry{},
		FakeIPFilter: []FakeIPEntry{}, DNSPolicy: []DNSPolicyEntry{}, TunExclude: []TunEntry{},
	}}
	data, version, err := ctx.sources()
	if err != nil {
		return ef, err
	}
	if expected != "" && expected != version {
		return ef, errSourcesChanged
	}
	ef.sources = data
	if data[ctx.subPath] == nil {
		return ef, fmt.Errorf("读取订阅 %s: %w", ctx.profile.File, os.ErrNotExist)
	}
	if ef.sub, err = parseSubscription(data[ctx.subPath]); err != nil {
		return ef, err
	}
	ef.draft.ProfileUID, ef.draft.SourceVersion = ctx.profile.UID, version
	if ef.rulesDoc, err = parseYAMLDoc(ctx.rulesPath, data[ctx.rulesPath]); err != nil {
		return ef, err
	}
	if ef.mergeDoc, err = parseYAMLDoc(ctx.mergePath, data[ctx.mergePath]); err != nil {
		return ef, err
	}
	if ef.clashDoc, err = parseYAMLDoc(ctx.clashPath, data[ctx.clashPath]); err != nil {
		return ef, err
	}
	for _, v := range scalarList(mapGet(mapGet(ef.clashDoc.Content[0], "tun"), "route-exclude-address")) {
		ef.draft.TunExclude = append(ef.draft.TunExclude, TunEntry{Value: v})
	}

	rules := ef.rulesDoc.Content[0]
	for _, sec := range []struct {
		key string
		out *[]RuleItem
	}{{"prepend", &ef.draft.Prepend}, {"append", &ef.draft.Append}} {
		if seq := mapGet(rules, sec.key); seq != nil && seq.Kind == yaml.SequenceNode {
			for _, c := range seq.Content {
				if c.Kind != yaml.ScalarNode {
					continue
				}
				item := ParseRule(c.Value)
				item.Note = noteOf(c)
				*sec.out = append(*sec.out, item)
			}
		}
	}
	if del := mapGet(rules, "delete"); del != nil {
		ef.deleteCount = len(del.Content)
	}

	merge := ef.mergeDoc.Content[0]
	if hosts := mapGet(merge, "hosts"); hosts != nil && hosts.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(hosts.Content); i += 2 {
			k, v := hosts.Content[i], hosts.Content[i+1]
			note := noteOf(k)
			if note == "" {
				note = noteOf(v)
			}
			ef.draft.Hosts = append(ef.draft.Hosts, HostEntry{Domain: k.Value, Value: strings.Join(scalarList(v), ", "), Note: note})
		}
	}
	if dns := mapGet(merge, "dns"); dns != nil && dns.Kind == yaml.MappingNode {
		if f := mapGet(dns, "fake-ip-filter"); f != nil {
			ef.fakeIPSet = true
			for _, c := range f.Content {
				ef.draft.FakeIPFilter = append(ef.draft.FakeIPFilter, FakeIPEntry{Value: c.Value, Note: noteOf(c)})
			}
		}
		if pol := mapGet(dns, "nameserver-policy"); pol != nil && pol.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(pol.Content); i += 2 {
				k, v := pol.Content[i], pol.Content[i+1]
				note := noteOf(k)
				if note == "" {
					note = noteOf(v)
				}
				ef.draft.DNSPolicy = append(ef.draft.DNSPolicy, DNSPolicyEntry{Domain: k.Value, Server: strings.Join(scalarList(v), ", "), Note: note})
			}
		}
	}
	return ef, nil
}

// subscriptionInfo reads what the subscription itself ships: rules, groups and
// its own fake-ip-filter list (which a merge override replaces wholesale).
type subscriptionInfo struct {
	rules     []string
	groups    []string
	fakeIP    []string
	hasFakeIP bool
}

func parseSubscription(data []byte) (subscriptionInfo, error) {
	var info subscriptionInfo
	var raw struct {
		Rules       []string `yaml:"rules"`
		ProxyGroups []struct {
			Name string `yaml:"name"`
		} `yaml:"proxy-groups"`
		DNS struct {
			FakeIPFilter []string `yaml:"fake-ip-filter"`
		} `yaml:"dns"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return info, fmt.Errorf("解析订阅: %w", err)
	}
	var probe struct {
		DNS map[string]interface{} `yaml:"dns"`
	}
	if err := yaml.Unmarshal(data, &probe); err != nil {
		return info, err
	}
	_, info.hasFakeIP = probe.DNS["fake-ip-filter"]
	info.rules = raw.Rules
	info.fakeIP = raw.DNS.FakeIPFilter
	for _, g := range raw.ProxyGroups {
		if g.Name != "" {
			info.groups = append(info.groups, g.Name)
		}
	}
	return info, nil
}

// runtimeRules returns the rules list of the generated clash-verge.yaml.
func readRuntime(path string) (*yaml.Node, []string, []string, error) {
	data, err := readOptional(path)
	if err != nil {
		return nil, nil, nil, err
	}
	doc, err := parseYAMLDoc(path, data)
	if err != nil {
		return nil, nil, nil, err
	}
	root := doc.Content[0]
	rules := scalarList(mapGet(root, "rules"))
	var groups []string
	if pg := mapGet(root, "proxy-groups"); pg != nil {
		for _, g := range pg.Content {
			if n := mapGet(g, "name"); n != nil && n.Value != "" {
				groups = append(groups, n.Value)
			}
		}
	}
	return doc, rules, groups, nil
}

// stripCustom removes the old prepend prefix / append suffix from the runtime
// rules, leaving what the subscription (plus global enhancements) contributes.
func stripCustom(runtime []string, oldPrepend, oldAppend []string) []string {
	out := runtime
	if hasPrefixRules(out, oldPrepend) {
		out = out[len(oldPrepend):]
	}
	if len(oldAppend) > 0 && len(out) >= len(oldAppend) && hasPrefixRules(out[len(out)-len(oldAppend):], oldAppend) {
		out = out[:len(out)-len(oldAppend)]
	}
	return out
}

func hasPrefixRules(list, prefix []string) bool {
	if len(prefix) > len(list) {
		return false
	}
	for i, p := range prefix {
		if canonicalRule(list[i]) != canonicalRule(p) {
			return false
		}
	}
	return true
}

func ruleStrings(items []RuleItem) []string {
	out := make([]string, 0, len(items))
	for _, r := range items {
		out = append(out, r.String())
	}
	return out
}

func fakeIPValues(list []FakeIPEntry) []string {
	out := make([]string, 0, len(list))
	for _, f := range list {
		out = append(out, f.Value)
	}
	return out
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (m Manager) vergeDNSOverride() (bool, error) {
	dir, err := m.DataDir()
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "verge.yaml"))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var v struct {
		EnableDNSSettings bool `yaml:"enable_dns_settings"`
	}
	if err := yaml.Unmarshal(data, &v); err != nil {
		return false, fmt.Errorf("verge.yaml: %w", err)
	}
	return v.EnableDNSSettings, nil
}
