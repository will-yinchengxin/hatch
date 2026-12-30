package vpn

import (
	"strings"
)

// ─── Custom rules (自定义规则) ────────────────────────────────────────────────
//
// The editor works on the *current* subscription's two enhancement files that
// Clash Verge Rev already links in profiles.yaml (`option.rules` and
// `option.merge`):
//
//   rules file  prepend / append (delete is preserved untouched)
//   merge file  hosts, dns.fake-ip-filter, dns.nameserver-policy (other keys kept)
//
// Saving patches the generated runtime (clash-verge.yaml) the same way Verge
// would and hot-reloads it through the core's Unix-socket API, so edits take
// effect immediately. The core validates the payload first: if it rejects the
// config nothing is written.

type RuleItem struct {
	Type      string `json:"type"`
	Value     string `json:"value"`
	Target    string `json:"target"`
	NoResolve bool   `json:"noResolve"`
	Raw       string `json:"raw"` // non-empty → advanced rule kept verbatim (AND/OR, MATCH, extra params…)
	Note      string `json:"note"`
}

type HostEntry struct {
	Domain string `json:"domain"`
	Value  string `json:"value"` // one or more IPs / domains, comma separated
	Note   string `json:"note"`
}

type FakeIPEntry struct {
	Value string `json:"value"`
	Note  string `json:"note"`
}

type DNSPolicyEntry struct {
	Domain string `json:"domain"`
	Server string `json:"server"` // one or more DNS servers, comma separated
	Note   string `json:"note"`
}

// RulesDraft is everything the custom-rules page edits.
type RulesDraft struct {
	ProfileUID    string           `json:"profileUid,omitempty"`
	SourceVersion string           `json:"sourceVersion,omitempty"`
	Prepend       []RuleItem       `json:"prepend"`
	Append        []RuleItem       `json:"append"`
	Hosts         []HostEntry      `json:"hosts"`
	FakeIPFilter  []FakeIPEntry    `json:"fakeIpFilter"`
	DNSPolicy     []DNSPolicyEntry `json:"dnsPolicy"`
	TunExclude    []TunEntry       `json:"tunExclude"` // global: Clash Verge config.yaml tun.route-exclude-address
}

// TunEntry is one CIDR whose traffic bypasses the TUN device entirely.
type TunEntry struct {
	Value string `json:"value"`
}

type RuleTypeInfo struct {
	Type        string `json:"type"`
	Label       string `json:"label"`
	Desc        string `json:"desc"`
	Placeholder string `json:"placeholder"`
	NoResolve   bool   `json:"noResolve"` // accepts the no-resolve flag
	Advanced    bool   `json:"advanced"`
}

type RulesState struct {
	Draft                 RulesDraft     `json:"draft"`
	ProfileUID            string         `json:"profileUid,omitempty"`
	SourceVersion         string         `json:"sourceVersion,omitempty"`
	ProfileName           string         `json:"profileName"`
	RulesFile             string         `json:"rulesFile"`
	MergeFile             string         `json:"mergeFile"`
	Groups                []string       `json:"groups"`
	RuleTypes             []RuleTypeInfo `json:"ruleTypes"`
	SubscriptionRuleCount int            `json:"subscriptionRuleCount"`
	HasCatchAll           bool           `json:"hasCatchAll"`
	SubscriptionEndsMatch bool           `json:"subscriptionEndsMatch"`
	SubscriptionFakeIP    []string       `json:"subscriptionFakeIp"`
	FakeIPOverridden      bool           `json:"fakeIpOverridden"`
	MissingFakeIP         []string       `json:"missingFakeIp"`
	DeleteCount           int            `json:"deleteCount"`
	CoreReachable         bool           `json:"coreReachable"`
	TunEnabled            bool           `json:"tunEnabled"`
	Warnings              []string       `json:"warnings"`
}

// RuleIssue points at one invalid draft entry so the UI can highlight it.
type RuleIssue struct {
	Section string `json:"section"` // prepend | append | hosts | fakeip | dns
	Index   int    `json:"index"`
	Message string `json:"message"`
}

type RulesSaveResult struct {
	SourceVersion string      `json:"sourceVersion,omitempty"`
	Saved         bool        `json:"saved"`
	Applied       bool        `json:"applied"` // hot-reloaded into the running core
	Message       string      `json:"message"`
	Issues        []RuleIssue `json:"issues"`
	Warnings      []string    `json:"warnings"`
}

// ruleTypes is the catalog shown in the editor; order = dropdown order.
var ruleTypes = []RuleTypeInfo{
	{Type: "DOMAIN-SUFFIX", Label: "域名（含子域名）", Desc: "最常用。填 example.com，会同时匹配 www.example.com、api.example.com", Placeholder: "example.com"},
	{Type: "DOMAIN", Label: "完整域名（精确）", Desc: "只匹配这一个域名，不包含它的子域名", Placeholder: "www.example.com"},
	{Type: "DOMAIN-KEYWORD", Label: "域名关键词", Desc: "域名里包含这个词就命中，如 google 会匹配 google.com、googleapis.com", Placeholder: "google"},
	{Type: "GEOSITE", Label: "网站分类（规则库）", Desc: "用内置规则库按类别匹配，如 openai、github、google、cn（国内网站）、category-ads-all（广告）", Placeholder: "openai"},
	{Type: "IP-CIDR", Label: "IP / IP 段", Desc: "填单个 IP 或网段，如 1.2.3.4 或 10.0.0.0/8；单个 IP 会自动补成 /32", Placeholder: "192.168.1.0/24", NoResolve: true},
	{Type: "GEOIP", Label: "国家/地区 IP", Desc: "按 IP 归属地匹配，如 CN（中国大陆）、LAN（局域网）", Placeholder: "CN", NoResolve: true},
	{Type: "PROCESS-NAME", Label: "应用（进程名）", Desc: "按发起连接的应用匹配，如 WeChat、Telegram；进程名可在「活动监视器」里查看", Placeholder: "WeChat"},
	{Type: "DST-PORT", Label: "目标端口", Desc: "按端口匹配，如 22（SSH）；支持 8000-9000 范围，多个用 / 分隔", Placeholder: "22"},
	{Type: "IP-CIDR6", Label: "IPv6 段", Desc: "IPv6 网段，如 2001:db8::/32", Placeholder: "2001:db8::/32", NoResolve: true, Advanced: true},
	{Type: "DOMAIN-REGEX", Label: "域名正则", Desc: "用正则表达式匹配域名（不能包含英文逗号）", Placeholder: `^.*\.example\.com$`, Advanced: true},
	{Type: "PROCESS-PATH", Label: "应用路径", Desc: "按应用可执行文件完整路径匹配", Placeholder: "/Applications/WeChat.app/Contents/MacOS/WeChat", Advanced: true},
	{Type: "SRC-IP-CIDR", Label: "来源 IP 段", Desc: "按发起连接的设备 IP 匹配（局域网共享时有用）", Placeholder: "192.168.1.10/32", Advanced: true},
	{Type: "SRC-PORT", Label: "来源端口", Desc: "按本地来源端口匹配", Placeholder: "50000-60000", Advanced: true},
	{Type: "NETWORK", Label: "传输协议", Desc: "tcp 或 udp", Placeholder: "udp", Advanced: true},
	{Type: "IP-ASN", Label: "IP 运营商 (ASN)", Desc: "按 IP 所属自治系统号匹配，如 13335（Cloudflare）", Placeholder: "13335", NoResolve: true, Advanced: true},
}

func ruleTypeInfo(t string) (RuleTypeInfo, bool) {
	for _, info := range ruleTypes {
		if info.Type == t {
			return info, true
		}
	}
	return RuleTypeInfo{}, false
}

// ─── Parse / format ──────────────────────────────────────────────────────────

func splitRule(s string) []string {
	parts := strings.Split(s, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

// canonicalRule removes spacing differences so file and runtime copies compare equal.
func canonicalRule(s string) string { return strings.Join(splitRule(s), ",") }

// ParseRule turns "TYPE,value,target[,no-resolve]" into a RuleItem. Anything
// that does not fit the simple form is kept verbatim in Raw.
func ParseRule(s string) RuleItem {
	s = strings.TrimSpace(s)
	parts := splitRule(s)
	item := RuleItem{Raw: s}
	if len(parts) == 0 {
		return item
	}
	t := strings.ToUpper(parts[0])
	item.Type = t
	if len(parts) >= 2 {
		item.Target = parts[len(parts)-1]
		if strings.EqualFold(item.Target, "no-resolve") && len(parts) >= 3 {
			item.Target = parts[len(parts)-2]
		}
	}
	info, known := ruleTypeInfo(t)
	if !known {
		return item
	}
	switch {
	case len(parts) == 3:
		return RuleItem{Type: t, Value: parts[1], Target: parts[2]}
	case len(parts) == 4 && strings.EqualFold(parts[3], "no-resolve") && info.NoResolve:
		return RuleItem{Type: t, Value: parts[1], Target: parts[2], NoResolve: true}
	}
	return item
}

// String renders the rule as Clash expects it.
func (r RuleItem) String() string {
	if strings.TrimSpace(r.Raw) != "" {
		return canonicalRule(r.Raw)
	}
	s := r.Type + "," + r.Value + "," + r.Target
	if info, ok := ruleTypeInfo(r.Type); ok && info.NoResolve && r.NoResolve {
		s += ",no-resolve"
	}
	return s
}
