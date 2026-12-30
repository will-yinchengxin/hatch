package vpn

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ─── YAML node helpers ───────────────────────────────────────────────────────

// Optional source files may be created on first edit. Keep their original
// bytes for optimistic locking, including formatting and comments.
func readOptional(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取 %s 失败: %w", filepath.Base(path), err)
	}
	return data, nil
}

func parseYAMLDoc(path string, data []byte) (*yaml.Node, error) {
	doc := &yaml.Node{Kind: yaml.DocumentNode}
	if len(bytes.TrimSpace(data)) > 0 {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		if err := dec.Decode(doc); err != nil && err != io.EOF {
			return nil, fmt.Errorf("%s 不是有效的 YAML: %w", filepath.Base(path), err)
		}
		if err := dec.Decode(new(yaml.Node)); err != io.EOF {
			return nil, fmt.Errorf("%s 只能包含一个有效的 YAML 文档", filepath.Base(path))
		}
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		if len(doc.Content) > 0 && !(doc.Content[0].Kind == yaml.ScalarNode && doc.Content[0].Tag == "!!null") {
			return nil, fmt.Errorf("%s 顶层不是键值结构", filepath.Base(path))
		}
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	return doc, nil
}

func encodeYAMLDoc(doc *yaml.Node) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func mapGet(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapSet(m *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = val
			return
		}
	}
	m.Content = append(m.Content, strNode(key, ""), val)
}

func mapDel(m *yaml.Node, key string) {
	if m == nil {
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

func mapOf(m *yaml.Node, key string) *yaml.Node {
	if n := mapGet(m, key); n != nil && n.Kind == yaml.MappingNode {
		return n
	}
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	mapSet(m, key, n)
	return n
}

func strNode(v, note string) *yaml.Node {
	n := &yaml.Node{}
	_ = n.Encode(v)
	if note != "" {
		n.LineComment = "# " + note
	}
	return n
}

func seqNode(values []string, notes []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	if len(values) == 0 {
		n.Style = yaml.FlowStyle
	}
	for i, v := range values {
		note := ""
		if i < len(notes) {
			note = notes[i]
		}
		n.Content = append(n.Content, strNode(v, note))
	}
	return n
}

// valuesNode writes one value as a scalar, several as a flow list.
func valuesNode(list string) *yaml.Node {
	vals := splitList(list)
	if len(vals) == 1 {
		return strNode(vals[0], "")
	}
	n := seqNode(vals, nil)
	n.Style = yaml.FlowStyle
	return n
}

func applyRulesDoc(doc *yaml.Node, d RulesDraft) {
	root := doc.Content[0]
	for _, sec := range []struct {
		key   string
		items []RuleItem
	}{{"prepend", d.Prepend}, {"append", d.Append}} {
		notes := make([]string, len(sec.items))
		for i, r := range sec.items {
			notes[i] = r.Note
		}
		mapSet(root, sec.key, seqNode(ruleStrings(sec.items), notes))
	}
	if mapGet(root, "delete") == nil {
		mapSet(root, "delete", seqNode(nil, nil))
	}
}

func applyMergeDoc(doc *yaml.Node, d RulesDraft, writeFake bool) {
	root := doc.Content[0]
	if len(d.Hosts) == 0 {
		mapDel(root, "hosts")
	} else {
		hosts := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, h := range d.Hosts {
			hosts.Content = append(hosts.Content, strNode(h.Domain, ""), valuesNode(h.Value))
			if h.Note != "" {
				hosts.Content[len(hosts.Content)-1].LineComment = "# " + h.Note
			}
		}
		mapSet(root, "hosts", hosts)
	}

	dns := mapGet(root, "dns")
	if dns == nil && (writeFake || len(d.DNSPolicy) > 0) {
		dns = mapOf(root, "dns")
	}
	if dns == nil {
		return
	}
	if writeFake {
		notes := make([]string, len(d.FakeIPFilter))
		for i, f := range d.FakeIPFilter {
			notes[i] = f.Note
		}
		mapSet(dns, "fake-ip-filter", seqNode(fakeIPValues(d.FakeIPFilter), notes))
	} else {
		mapDel(dns, "fake-ip-filter")
	}
	if len(d.DNSPolicy) == 0 {
		mapDel(dns, "nameserver-policy")
	} else {
		pol := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, p := range d.DNSPolicy {
			pol.Content = append(pol.Content, strNode(p.Domain, ""), valuesNode(p.Server))
			if p.Note != "" {
				pol.Content[len(pol.Content)-1].LineComment = "# " + p.Note
			}
		}
		mapSet(dns, "nameserver-policy", pol)
	}
	if len(dns.Content) == 0 {
		mapDel(root, "dns")
	}
}

func tunExcludesChanged(old, next []TunEntry) bool {
	if len(old) != len(next) {
		return true
	}
	for i, v := range old {
		cidr, _, err := normalizeCIDR(v.Value)
		if err != nil || cidr != next[i].Value {
			return true
		}
	}
	return false
}

func shouldWriteFakeIP(old enhanceFiles, nd RulesDraft, sub subscriptionInfo) bool {
	// Preserve existing explicit overrides (including []) on unrelated edits.
	if old.fakeIPSet && sameFakeIP(old.draft.FakeIPFilter, nd.FakeIPFilter) {
		return true
	}
	values := fakeIPValues(nd.FakeIPFilter)
	return len(values) > 0 && !sameStrings(values, sub.fakeIP)
}

// The UI starts from the subscription list when no merge override exists.
// Only replace that layer. An unchanged list must not touch global filters.
func patchFakeIP(dns *yaml.Node, old enhanceFiles, nd RulesDraft, writeFake bool, sub subscriptionInfo) {
	before, after := sub.fakeIP, sub.fakeIP
	if old.fakeIPSet {
		before = fakeIPValues(old.draft.FakeIPFilter)
	}
	if writeFake {
		after = fakeIPValues(nd.FakeIPFilter)
	}
	if sameStrings(before, after) {
		return
	}
	owned := map[string]bool{}
	for _, v := range before {
		owned[v] = true
	}
	seen := map[string]bool{}
	var merged []string
	for _, v := range scalarList(mapGet(dns, "fake-ip-filter")) {
		if !owned[v] {
			merged = append(merged, v)
			seen[v] = true
		}
	}
	for _, v := range after {
		if !seen[v] {
			merged = append(merged, v)
			seen[v] = true
		}
	}
	if len(merged) == 0 && !sub.hasFakeIP {
		mapDel(dns, "fake-ip-filter")
		return
	}
	mapSet(dns, "fake-ip-filter", seqNode(merged, nil))
}

// patchRuntime rewrites the generated runtime config the way Clash Verge would
// after the enhancement files change: swap the custom rule blocks, re-merge
// hosts / nameserver-policy keys and replace (or restore) fake-ip-filter.
func patchRuntime(root *yaml.Node, old enhanceFiles, nd RulesDraft, writeFake bool, sub subscriptionInfo) {
	if tunExcludesChanged(old.draft.TunExclude, nd.TunExclude) {
		tun := mapOf(root, "tun")
		if len(nd.TunExclude) == 0 {
			mapDel(tun, "route-exclude-address")
		} else {
			mapSet(tun, "route-exclude-address", seqNode(tunValues(nd.TunExclude), nil))
		}
	}
	runtimeRules := scalarList(mapGet(root, "rules"))
	middle := stripCustom(runtimeRules, ruleStrings(old.draft.Prepend), ruleStrings(old.draft.Append))
	merged := append(append(append([]string{}, ruleStrings(nd.Prepend)...), middle...), ruleStrings(nd.Append)...)
	mapSet(root, "rules", seqNode(merged, nil))

	hosts := mapGet(root, "hosts")
	if hosts == nil || hosts.Kind != yaml.MappingNode {
		hosts = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	for _, h := range old.draft.Hosts {
		mapDel(hosts, h.Domain)
	}
	for _, h := range nd.Hosts {
		mapSet(hosts, h.Domain, valuesNode(h.Value))
	}
	if len(hosts.Content) > 0 {
		mapSet(root, "hosts", hosts)
	} else {
		mapDel(root, "hosts")
	}

	dns := mapGet(root, "dns")
	if dns == nil || dns.Kind != yaml.MappingNode {
		if !writeFake && !(old.fakeIPSet && sub.hasFakeIP) && len(nd.DNSPolicy) == 0 {
			return
		}
		dns = mapOf(root, "dns")
	}
	patchFakeIP(dns, old, nd, writeFake, sub)
	pol := mapGet(dns, "nameserver-policy")
	if pol == nil || pol.Kind != yaml.MappingNode {
		pol = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	for _, p := range old.draft.DNSPolicy {
		mapDel(pol, p.Domain)
	}
	for _, p := range nd.DNSPolicy {
		mapSet(pol, p.Domain, valuesNode(p.Server))
	}
	if len(pol.Content) > 0 {
		mapSet(dns, "nameserver-policy", pol)
	} else {
		mapDel(dns, "nameserver-policy")
	}
}
