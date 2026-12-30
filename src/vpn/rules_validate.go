package vpn

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
)

// ─── Normalize / validate ────────────────────────────────────────────────────

var (
	portSpecRe   = regexp.MustCompile(`^\d+(-\d+)?(/\d+(-\d+)?)*$`)
	geoCodeRe    = regexp.MustCompile(`^!?[A-Za-z0-9_@-]+$`)
	digitsRe     = regexp.MustCompile(`^\d+$`)
	whitespaceRe = regexp.MustCompile(`\s`)
)

// cleanHost turns pasted URLs like "https://www.a.com:8443/x" into "www.a.com".
func cleanHost(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.Index(v, "://"); i >= 0 {
		v = v[i+3:]
	}
	if i := strings.IndexAny(v, "/?#"); i >= 0 {
		v = v[:i]
	}
	if i := strings.LastIndex(v, "@"); i >= 0 {
		v = v[i+1:]
	}
	if h, _, err := net.SplitHostPort(v); err == nil {
		v = h
	}
	v = strings.Trim(v, "[]")
	return strings.ToLower(strings.Trim(v, "."))
}

func plainIP(v string) net.IP {
	return net.ParseIP(strings.Trim(strings.TrimSpace(v), "[]"))
}

// normalizeCIDR accepts "1.2.3.4" → "1.2.3.4/32" and reports whether it is IPv6.
func normalizeCIDR(v string) (string, bool, error) {
	v = strings.TrimSpace(v)
	if ip := plainIP(v); ip != nil {
		if ip.To4() != nil {
			return ip.String() + "/32", false, nil
		}
		return ip.String() + "/128", true, nil
	}
	ip, n, err := net.ParseCIDR(v)
	if err != nil {
		return "", false, fmt.Errorf("「%s」不是有效的 IP 或网段，例：192.168.1.0/24", v)
	}
	// Keep the address as written (e.g. 172.19.0.0/12): the core accepts it,
	// and rewriting it to the network address would silently change user data.
	ones, _ := n.Mask.Size()
	return fmt.Sprintf("%s/%d", ip.String(), ones), ip.To4() == nil, nil
}

func checkDomainLike(v string) error {
	if v == "" {
		return errors.New("域名不能为空")
	}
	if whitespaceRe.MatchString(v) || strings.ContainsAny(v, ",:/") {
		return fmt.Errorf("「%s」不是有效的域名", v)
	}
	return nil
}

// normalizeRule cleans user input (pasted URLs, bare IPs…) and validates it.
func normalizeRule(r RuleItem) (RuleItem, error) {
	kind := r.Type
	if strings.TrimSpace(r.Raw) != "" {
		kind = splitRule(r.Raw)[0]
	}
	if strings.EqualFold(strings.TrimSpace(kind), "FINAL") {
		return r, errors.New("Mihomo 不支持 FINAL 规则，请改用 MATCH")
	}
	r.Note = strings.TrimSpace(strings.ReplaceAll(r.Note, "\n", " "))
	if raw := strings.TrimSpace(r.Raw); raw != "" {
		if strings.ContainsAny(raw, "\n\r") {
			return r, errors.New("一条规则只能写一行")
		}
		if len(splitRule(raw)) < 2 {
			return r, fmt.Errorf("「%s」格式不对，应为 类型,值,目标", raw)
		}
		parsed := ParseRule(raw)
		if parsed.Raw == "" {
			parsed.Note = r.Note
			return normalizeRule(parsed)
		}
		r.Raw = canonicalRule(raw)
		return r, nil
	}

	r.Type = strings.ToUpper(strings.TrimSpace(r.Type))
	r.Value = strings.TrimSpace(r.Value)
	r.Target = strings.TrimSpace(r.Target)
	info, ok := ruleTypeInfo(r.Type)
	if !ok {
		return r, fmt.Errorf("不支持的规则类型「%s」，复杂规则请用「原样编辑」", r.Type)
	}
	if r.Target == "" {
		return r, errors.New("请选择命中后去哪里（直连 / 代理组 / 拦截）")
	}
	if strings.ContainsAny(r.Target, ",\n") {
		return r, fmt.Errorf("目标「%s」包含非法字符", r.Target)
	}
	if r.Value == "" {
		return r, fmt.Errorf("请填写%s", info.Label)
	}
	if strings.Contains(r.Value, ",") {
		return r, errors.New("值里不能包含英文逗号，多个值请拆成多条规则")
	}

	switch r.Type {
	case "DOMAIN", "DOMAIN-SUFFIX":
		r.Value = cleanHost(r.Value)
		if r.Type == "DOMAIN-SUFFIX" {
			r.Value = strings.TrimPrefix(strings.TrimPrefix(r.Value, "+."), "*.")
		}
		if err := checkDomainLike(r.Value); err != nil {
			return r, err
		}
		if plainIP(r.Value) != nil {
			r.Type, r.NoResolve = "IP-CIDR", true
			return normalizeRule(r)
		}
	case "DOMAIN-KEYWORD":
		r.Value = strings.ToLower(r.Value)
		if whitespaceRe.MatchString(r.Value) {
			return r, errors.New("关键词不能包含空格")
		}
	case "DOMAIN-REGEX":
		if _, err := regexp.Compile(r.Value); err != nil {
			return r, fmt.Errorf("正则表达式无效: %v", err)
		}
	case "GEOSITE":
		r.Value = strings.ToLower(r.Value)
		if !geoCodeRe.MatchString(r.Value) {
			return r, fmt.Errorf("「%s」不是有效的分类名，例：openai、cn", r.Value)
		}
	case "GEOIP":
		if !geoCodeRe.MatchString(r.Value) {
			return r, fmt.Errorf("「%s」不是有效的地区代码，例：CN、LAN", r.Value)
		}
		if len(r.Value) == 2 {
			r.Value = strings.ToUpper(r.Value)
		}
	case "IP-CIDR", "IP-CIDR6":
		cidr, v6, err := normalizeCIDR(r.Value)
		if err != nil {
			return r, err
		}
		r.Value = cidr
		r.Type = "IP-CIDR"
		if v6 {
			r.Type = "IP-CIDR6"
		}
	case "SRC-IP-CIDR":
		cidr, _, err := normalizeCIDR(r.Value)
		if err != nil {
			return r, err
		}
		r.Value = cidr
	case "DST-PORT", "SRC-PORT":
		if !portSpecRe.MatchString(r.Value) {
			return r, fmt.Errorf("「%s」不是有效的端口，例：22、8000-9000、80/443", r.Value)
		}
	case "NETWORK":
		r.Value = strings.ToLower(r.Value)
		if r.Value != "tcp" && r.Value != "udp" {
			return r, errors.New("协议只能是 tcp 或 udp")
		}
	case "IP-ASN":
		if !digitsRe.MatchString(r.Value) {
			return r, fmt.Errorf("「%s」不是有效的 ASN 号", r.Value)
		}
	case "PROCESS-NAME", "PROCESS-PATH":
		// free text, comma already rejected
	}
	if !info.NoResolve {
		r.NoResolve = false
	}
	return r, nil
}

func normalizeHostEntry(h HostEntry) (HostEntry, error) {
	h.Domain = strings.TrimSpace(h.Domain)
	if !strings.HasPrefix(h.Domain, "*") && !strings.HasPrefix(h.Domain, "+.") {
		h.Domain = cleanHost(h.Domain)
	}
	h.Note = strings.TrimSpace(h.Note)
	if err := checkDomainLike(h.Domain); err != nil {
		return h, err
	}
	vals := splitList(h.Value)
	if len(vals) == 0 {
		return h, fmt.Errorf("请填写「%s」要解析到的 IP", h.Domain)
	}
	for _, v := range vals {
		if plainIP(v) == nil && checkDomainLike(v) != nil {
			return h, fmt.Errorf("「%s」不是有效的 IP 或域名", v)
		}
	}
	h.Value = strings.Join(vals, ", ")
	return h, nil
}

func normalizeFakeIP(f FakeIPEntry) (FakeIPEntry, error) {
	f.Value = strings.ToLower(strings.TrimSpace(f.Value))
	if strings.Contains(f.Value, "://") {
		f.Value = cleanHost(f.Value)
	}
	f.Note = strings.TrimSpace(f.Note)
	if f.Value == "" || whitespaceRe.MatchString(f.Value) || strings.ContainsAny(f.Value, ",/") {
		return f, fmt.Errorf("「%s」不是有效的域名规则，例：*.lan、+.example.com", f.Value)
	}
	return f, nil
}

func normalizeDNSPolicy(p DNSPolicyEntry) (DNSPolicyEntry, error) {
	p.Domain = strings.TrimSpace(p.Domain)
	p.Note = strings.TrimSpace(p.Note)
	if p.Domain == "" || whitespaceRe.MatchString(p.Domain) {
		return p, errors.New("请填写域名，例：+.corp.example.com")
	}
	servers := splitList(p.Server)
	if len(servers) == 0 {
		return p, fmt.Errorf("请填写「%s」使用的 DNS 服务器", p.Domain)
	}
	for _, s := range servers {
		if whitespaceRe.MatchString(s) {
			return p, fmt.Errorf("「%s」不是有效的 DNS 地址", s)
		}
	}
	p.Server = strings.Join(servers, ", ")
	return p, nil
}

// splitList splits on commas / newlines / whitespace and drops blanks.
func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == '\n' || r == '\r' || r == ' ' || r == '\t' || r == '、' || r == ';'
	})
}

// NormalizeDraft cleans every entry; issues lists the entries that are invalid.
func NormalizeDraft(d RulesDraft) (RulesDraft, []RuleIssue) {
	out := RulesDraft{ProfileUID: d.ProfileUID, SourceVersion: d.SourceVersion}
	var issues []RuleIssue
	add := func(section string, i int, err error) {
		issues = append(issues, RuleIssue{Section: section, Index: i, Message: err.Error()})
	}
	for _, list := range []struct {
		name string
		in   []RuleItem
		out  *[]RuleItem
	}{{"prepend", d.Prepend, &out.Prepend}, {"append", d.Append, &out.Append}} {
		*list.out = []RuleItem{}
		for i, r := range list.in {
			n, err := normalizeRule(r)
			if err != nil {
				add(list.name, i, err)
			}
			*list.out = append(*list.out, n)
		}
	}
	out.Hosts = []HostEntry{}
	seenHost := map[string]int{}
	for i, h := range d.Hosts {
		n, err := normalizeHostEntry(h)
		if err == nil {
			if j, dup := seenHost[n.Domain]; dup {
				err = fmt.Errorf("「%s」与第 %d 条重复", n.Domain, j+1)
			}
			seenHost[n.Domain] = i
		}
		if err != nil {
			add("hosts", i, err)
		}
		out.Hosts = append(out.Hosts, n)
	}
	out.FakeIPFilter = []FakeIPEntry{}
	for i, f := range d.FakeIPFilter {
		n, err := normalizeFakeIP(f)
		if err != nil {
			add("fakeip", i, err)
		}
		out.FakeIPFilter = append(out.FakeIPFilter, n)
	}
	out.DNSPolicy = []DNSPolicyEntry{}
	seenPolicy := map[string]int{}
	for i, p := range d.DNSPolicy {
		n, err := normalizeDNSPolicy(p)
		if err == nil {
			if j, dup := seenPolicy[n.Domain]; dup {
				err = fmt.Errorf("「%s」与第 %d 条重复", n.Domain, j+1)
			}
			seenPolicy[n.Domain] = i
		}
		if err != nil {
			add("dns", i, err)
		}
		out.DNSPolicy = append(out.DNSPolicy, n)
	}
	out.TunExclude = []TunEntry{}
	seenTun := map[string]int{}
	for i, t := range d.TunExclude {
		cidr, _, err := normalizeCIDR(t.Value)
		if err == nil {
			if j, dup := seenTun[cidr]; dup {
				err = fmt.Errorf("「%s」与第 %d 条重复", cidr, j+1)
			}
			seenTun[cidr] = i
		} else {
			cidr = strings.TrimSpace(t.Value)
		}
		if err != nil {
			add("tun", i, err)
		}
		out.TunExclude = append(out.TunExclude, TunEntry{Value: cidr})
	}
	return out, issues
}

// ParseRuleLines turns pasted text into rules: full "TYPE,value,target" lines
// are parsed, bare domains / IPs / URLs become DOMAIN-SUFFIX / IP-CIDR rules
// pointing at target.
func ParseRuleLines(text, target string) []RuleItem {
	out := []RuleItem{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, " #"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "- "))
		line = strings.Trim(line, `'"`)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, ",") {
			out = append(out, ParseRule(line))
			continue
		}
		for _, v := range splitList(line) {
			r := RuleItem{Type: "DOMAIN-SUFFIX", Value: v, Target: target}
			if _, _, err := normalizeCIDR(v); err == nil {
				r.Type, r.NoResolve = "IP-CIDR", true
			}
			if n, err := normalizeRule(r); err == nil {
				r = n
			}
			out = append(out, r)
		}
	}
	return out
}
