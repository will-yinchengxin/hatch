package vpn

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

type LiveNode struct {
	Name  string `json:"name"`
	Delay int    `json:"delay"`
	Kind  string `json:"kind"` // node | group | builtin | unknown
}

type LiveGroup struct {
	Name  string     `json:"name"`
	Type  string     `json:"type"`
	Now   string     `json:"now"`
	Nodes []LiveNode `json:"nodes"`
}

type ConnectionMetadata struct {
	Host          string `json:"host"`
	DestinationIP string `json:"destinationIP"`
	SourceIP      string `json:"sourceIP"`
	SourcePort    string `json:"sourcePort"`
	Process       string `json:"process"`
	ProcessPath   string `json:"processPath"`
}

type LiveConnection struct {
	ID          string             `json:"id"`
	Metadata    ConnectionMetadata `json:"metadata"`
	Chains      []string           `json:"chains"`
	Rule        string             `json:"rule"`
	RulePayload string             `json:"rulePayload"`
	Upload      int64              `json:"upload"`
	Download    int64              `json:"download"`
	Start       string             `json:"start"`
}

type DNSAnswer struct {
	Name string `json:"name"`
	Type uint16 `json:"type"`
	TTL  uint32 `json:"TTL"`
	Data string `json:"data"`
}

type DNSResult struct {
	Status int         `json:"Status"`
	Answer []DNSAnswer `json:"Answer"`
}

type ProxyPorts struct {
	Mixed int `json:"mixed-port"`
	HTTP  int `json:"port"`
	SOCKS int `json:"socks-port"`
}

type EndpointCheck struct {
	Name         string   `json:"name"`
	URL          string   `json:"url"`
	Status       int      `json:"status"`
	Milliseconds int64    `json:"milliseconds"`
	Error        string   `json:"error"`
	Target       string   `json:"target"`
	Rule         string   `json:"rule"`
	Uncertain    bool     `json:"uncertain"`
	LiveRule     string   `json:"liveRule"`
	Chains       []string `json:"chains"`
}

func (m Manager) SetMode(mode string) error {
	switch mode {
	case "rule", "global", "direct":
	default:
		return fmt.Errorf("未知代理模式: %q", mode)
	}
	_, err := m.requestAPI(http.MethodPatch, "/configs", map[string]string{"mode": mode}, 3*time.Second)
	return err
}

func (m Manager) LiveGroups() ([]LiveGroup, error) {
	data, err := m.queryAPI("/proxies")
	if err != nil {
		return nil, err
	}
	var response coreProxiesResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, err
	}
	groups := []LiveGroup{}
	for name, p := range response.Proxies {
		if p.All == nil {
			continue
		}
		group := LiveGroup{Name: name, Type: p.Type, Now: p.Now, Nodes: []LiveNode{}}
		for _, name := range p.All {
			node := response.Proxies[name]
			group.Nodes = append(group.Nodes, LiveNode{
				Name: name, Kind: node.kind(), Delay: response.delayOf(name),
			})
		}
		groups = append(groups, group)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	return groups, nil
}

func (m Manager) SelectNode(group, node string) error {
	if group == "" || group == "." || group == ".." || node == "" {
		return fmt.Errorf("请选择有效的策略组和节点")
	}
	_, err := m.requestAPI(http.MethodPut, "/proxies/"+url.PathEscape(group), map[string]string{"name": node}, 3*time.Second)
	return err
}

func (m Manager) TestGroupDelay(group string) (map[string]int, error) {
	defer m.beginStatusChange()()
	if group == "" || group == "." || group == ".." {
		return nil, fmt.Errorf("请选择有效的策略组")
	}
	params := url.Values{"url": {"https://www.gstatic.com/generate_204"}, "timeout": {"5000"}}
	data, err := m.requestAPI(http.MethodGet, "/group/"+url.PathEscape(group)+"/delay?"+params.Encode(), nil, 8*time.Second)
	if err != nil {
		return nil, err
	}
	var delays map[string]int
	err = json.Unmarshal(data, &delays)
	return delays, err
}

func (m Manager) LookupDNS(host string) (DNSResult, error) {
	if host == "" || net.ParseIP(host) != nil || strings.ContainsAny(host, " /?#@,:") {
		return DNSResult{}, fmt.Errorf("请输入要查询的域名")
	}
	params := url.Values{"name": {host}, "type": {"A"}}
	data, err := m.queryAPI("/dns/query?" + params.Encode())
	if err != nil {
		return DNSResult{}, err
	}
	var result DNSResult
	err = json.Unmarshal(data, &result)
	return result, err
}

func (m Manager) Connections() ([]LiveConnection, error) {
	data, err := m.queryAPI("/connections")
	if err != nil {
		return nil, err
	}
	var result struct {
		Connections []LiveConnection `json:"connections"`
	}
	err = json.Unmarshal(data, &result)
	return result.Connections, err
}

func (m Manager) CloseConnections(id string) error {
	path := "/connections"
	if id != "" {
		if id == "." || id == ".." {
			return fmt.Errorf("无效连接 ID")
		}
		path += "/" + url.PathEscape(id)
	}
	_, err := m.requestAPI(http.MethodDelete, path, nil, 3*time.Second)
	return err
}

func (m Manager) FlushFakeIP() error {
	_, err := m.requestAPI(http.MethodPost, "/cache/fakeip/flush", nil, 3*time.Second)
	return err
}

func (m Manager) LiveProxyPorts() (ProxyPorts, error) {
	live := m.collectLiveStatus(true)
	return decodeProxyPorts(live.configs, live.configsErr)
}

func decodeProxyPorts(data []byte, err error) (ProxyPorts, error) {
	if err != nil {
		return ProxyPorts{}, err
	}
	var ports ProxyPorts
	err = json.Unmarshal(data, &ports)
	return ports, err
}

func (m Manager) CheckEndpoints() ([]EndpointCheck, error) {
	ports, err := decodeProxyPorts(m.queryAPI("/configs"))
	if err != nil {
		return nil, err
	}
	port := ports.Mixed
	if port <= 0 {
		port = ports.HTTP
	}
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("Mihomo 没有可用的 HTTP 或 mixed 代理端口")
	}

	proxy := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port)}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy)}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout: 7 * time.Second, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	endpoints := []EndpointCheck{
		{Name: "GitHub", URL: "https://github.com/"},
		{Name: "Anthropic", URL: "https://api.anthropic.com/"},
		{Name: "OpenAI", URL: "https://api.openai.com/v1/models"},
		{Name: "Google", URL: "https://www.google.com/generate_204"},
		{Name: "npm", URL: "https://registry.npmjs.org/"},
		{Name: "PyPI", URL: "https://pypi.org/simple/"},
	}
	var snapshot ruleSnapshot
	_, ruleErr := m.readRules(&snapshot)
	var probes sync.WaitGroup
	sources := make([]string, len(endpoints))
	for i := range endpoints {
		check := &endpoints[i]
		if ruleErr == nil {
			r := snapshot.match(check.URL)
			check.Target, check.Rule, check.Uncertain = r.Target, r.Rule, r.UncertainCount > 0
		}
		probes.Add(1)
		go func() {
			defer probes.Done()
			req, err := http.NewRequest(http.MethodHead, check.URL, nil)
			if err != nil {
				check.Error = err.Error()
				return
			}
			req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
				GotConn: func(conn httptrace.GotConnInfo) {
					sources[i] = conn.Conn.LocalAddr().String()
				},
			}))
			start := time.Now()
			resp, err := client.Do(req)
			check.Milliseconds = time.Since(start).Milliseconds()
			if err != nil {
				check.Error = err.Error()
				return
			}
			defer resp.Body.Close()
			check.Status = resp.StatusCode
		}()
	}
	probes.Wait()
	// A short-lived probe can close before the snapshot. Match only our own
	// local TCP endpoint and host so another app's route is never attributed to it.
	if connections, err := m.Connections(); err == nil {
		for i := range endpoints {
			check := &endpoints[i]
			host, _ := parseTestInput(check.URL)
			for _, conn := range connections {
				md := conn.Metadata
				if md.Host == host && net.JoinHostPort(md.SourceIP, md.SourcePort) == sources[i] {
					check.LiveRule = strings.TrimSpace(conn.Rule + " " + conn.RulePayload)
					check.Chains = conn.Chains
					break
				}
			}
		}
	}
	return endpoints, nil
}
