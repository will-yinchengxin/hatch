package vpn

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

type coreProxy struct {
	Type    string   `json:"type"`
	Now     string   `json:"now"`
	All     []string `json:"all"`
	Alive   *bool    `json:"alive"`
	History []struct {
		Delay int `json:"delay"`
	} `json:"history"`
}

type coreProxiesResponse struct {
	Proxies map[string]coreProxy `json:"proxies"`
}

func (p coreProxy) kind() string {
	if p.All != nil {
		return "group"
	}
	switch p.Type {
	case "Selector", "URLTest", "Fallback", "LoadBalance", "Relay":
		return "group"
	case "Direct", "Reject", "RejectDrop", "Compatible", "Pass", "DNS":
		return "builtin"
	case "":
		return "unknown"
	default:
		return "node"
	}
}

// delayOf follows the current selection, bounding the walk for cyclic groups.
func (r coreProxiesResponse) delayOf(name string) int {
	for hops := 0; hops < len(r.Proxies); hops++ {
		p := r.Proxies[name]
		switch p.kind() {
		case "group":
			if p.Now == "" {
				return 0
			}
			name = p.Now
		case "node":
			if p.Alive != nil && !*p.Alive {
				return -1
			}
			if n := len(p.History); n > 0 {
				if delay := p.History[n-1].Delay; delay > 0 {
					return delay
				}
				return -1
			}
			return 0
		default:
			return 0
		}
	}
	return 0
}

// ─── Status ──────────────────────────────────────────────────────────────────

// ReadStatus combines Verge metadata with a single batch of live core responses.
func (m Manager) ReadStatus() Status {
	dir, err := m.DataDir()
	if err != nil {
		return Status{}
	}
	profiles, _ := os.ReadFile(filepath.Join(dir, "profiles.yaml"))
	status, _ := m.readStatusSnapshot(dir, profiles)
	return status
}

func (m Manager) readStatusSnapshot(dir string, profiles []byte) (Status, bool) {
	status := readStatusMetadata(dir, profiles)
	live := m.collectLiveStatus()
	applyLiveStatus(&status, live, profiles)
	applyCoreConfig(&status, dir, live.configs)
	// Detect TUN virtual interface (Clash uses 198.18.0.0/15 subnet)
	if status.TUNEnabled {
		if iface, ip := detectTUNInterface(); iface != "" {
			status.TUNInterface = iface + ": " + ip
		}
	}
	return status, live.versionOK
}

func readStatusMetadata(dir string, data []byte) Status {
	var status Status
	// Parse verge.yaml for proxy/TUN flags
	if data, err := os.ReadFile(filepath.Join(dir, "verge.yaml")); err == nil {
		var verge struct {
			EnableSystemProxy bool `yaml:"enable_system_proxy"`
			EnableTUNMode     bool `yaml:"enable_tun_mode"`
		}
		if yaml.Unmarshal(data, &verge) == nil {
			status.SystemProxyEnabled = verge.EnableSystemProxy
			status.TUNEnabled = verge.EnableTUNMode
		}
	}

	// Parse profiles.yaml for traffic stats (upload/download/total/expire)
	if data != nil {
		var raw struct {
			Current string `yaml:"current"`
			Items   []struct {
				UID   string `yaml:"uid"`
				Extra struct {
					Upload   int64 `yaml:"upload"`
					Download int64 `yaml:"download"`
					Total    int64 `yaml:"total"`
					Expire   int64 `yaml:"expire"`
				} `yaml:"extra"`
			} `yaml:"items"`
		}
		if yaml.Unmarshal(data, &raw) == nil {
			for _, item := range raw.Items {
				if item.UID == raw.Current {
					status.Upload = item.Extra.Upload
					status.Download = item.Extra.Download
					status.Total = item.Extra.Total
					status.ExpireAt = item.Extra.Expire
					break
				}
			}
		}
	}

	return status
}

type liveStatusResponses struct {
	proxies, configs, version, connections []byte
	versionOK                              bool
}

func (m Manager) collectLiveStatus() liveStatusResponses {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var responses liveStatusResponses
	requests := []struct {
		path string
		body *[]byte
	}{
		{"/proxies", &responses.proxies}, {"/configs", &responses.configs},
		{"/version", &responses.version}, {"/connections", &responses.connections},
	}
	var wg sync.WaitGroup
	for _, req := range requests {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if data, err := m.requestContext(ctx, "GET", req.path, nil); err == nil {
				*req.body = data
				if req.path == "/version" {
					responses.versionOK = true
				}
			}
		}()
	}
	wg.Wait()
	return responses
}

func applyLiveStatus(status *Status, live liveStatusResponses, profiles []byte) {
	if live.proxies == nil {
		readCachedProxyGroups(status, profiles)
	} else {
		readLiveProxyGroups(status, live.proxies)
	}
	readCoreLive(status, live.version, live.connections)
}

func readLiveProxyGroups(status *Status, apiData []byte) {
	var result coreProxiesResponse
	if json.Unmarshal(apiData, &result) == nil {
		groupType := map[string]string{"Selector": "select", "URLTest": "url-test", "Fallback": "fallback", "LoadBalance": "load-balance"}
		for name, p := range result.Proxies {
			if groupType[p.Type] == "" || name == "GLOBAL" {
				continue
			}
			status.ProxyGroups = append(status.ProxyGroups, ProxyGroup{
				Name:  name,
				Node:  p.Now,
				Delay: result.delayOf(p.Now),
				Type:  groupType[p.Type],
			})
		}
		// Sort: real server selections first, then meta (DIRECT/chain), alpha within each tier
		isRealNode := func(node string) bool {
			return result.Proxies[node].kind() == "node"
		}
		// Manual (select) groups come first: the first one is "the" current node.
		sort.Slice(status.ProxyGroups, func(i, j int) bool {
			iSel, jSel := status.ProxyGroups[i].Type == "select", status.ProxyGroups[j].Type == "select"
			if iSel != jSel {
				return iSel
			}
			iReal := isRealNode(status.ProxyGroups[i].Node)
			jReal := isRealNode(status.ProxyGroups[j].Node)
			if iReal != jReal {
				return iReal
			}
			return status.ProxyGroups[i].Name < status.ProxyGroups[j].Name
		})
		if len(status.ProxyGroups) > 0 {
			status.CurrentGroup = status.ProxyGroups[0].Name
			status.CurrentNode = status.ProxyGroups[0].Node
			status.NodeDelay = status.ProxyGroups[0].Delay
		}
	}
}

func readCachedProxyGroups(status *Status, data []byte) {
	// Fallback: read from profiles.yaml selected[] (may be stale)
	if data != nil {
		var raw struct {
			Current string `yaml:"current"`
			Items   []struct {
				UID      string `yaml:"uid"`
				Selected []struct {
					Name string `yaml:"name"`
					Now  string `yaml:"now"`
				} `yaml:"selected"`
			} `yaml:"items"`
		}
		if yaml.Unmarshal(data, &raw) == nil {
			for _, item := range raw.Items {
				if item.UID == raw.Current {
					for _, sel := range item.Selected {
						status.ProxyGroups = append(status.ProxyGroups, ProxyGroup{
							Name: sel.Name, Node: sel.Now,
						})
					}
					if len(item.Selected) > 0 {
						status.CurrentGroup = item.Selected[0].Name
						status.CurrentNode = item.Selected[0].Now
					}
					break
				}
			}
		}
	}
}

func applyCoreConfig(status *Status, dir string, data []byte) {
	// Live TUN excluded routes from Clash API
	if apiData := data; apiData != nil {
		var result struct {
			Mode string `json:"mode"`
			TUN  struct {
				RouteExcludeAddress []string `json:"route-exclude-address"`
			} `json:"tun"`
		}
		if json.Unmarshal(apiData, &result) == nil {
			status.Mode = strings.ToLower(result.Mode)
			if len(result.TUN.RouteExcludeAddress) > 0 {
				status.TUNExcludedCIDRs = result.TUN.RouteExcludeAddress
			}
		}
	}
	// Fallback: read excluded CIDRs from clash-verge.yaml (all known key variants)
	if len(status.TUNExcludedCIDRs) == 0 {
		if data, err := os.ReadFile(filepath.Join(dir, "clash-verge.yaml")); err == nil {
			var cvConfig struct {
				TUN struct {
					RouteExcludeAddress      []string `yaml:"route-exclude-address"`
					Inet4RouteExcludeAddress []string `yaml:"inet4-route-exclude-address"`
					ExcludeAddress           []string `yaml:"exclude-address"`
				} `yaml:"tun"`
			}
			if yaml.Unmarshal(data, &cvConfig) == nil {
				switch {
				case len(cvConfig.TUN.RouteExcludeAddress) > 0:
					status.TUNExcludedCIDRs = cvConfig.TUN.RouteExcludeAddress
				case len(cvConfig.TUN.Inet4RouteExcludeAddress) > 0:
					status.TUNExcludedCIDRs = cvConfig.TUN.Inet4RouteExcludeAddress
				case len(cvConfig.TUN.ExcludeAddress) > 0:
					status.TUNExcludedCIDRs = cvConfig.TUN.ExcludeAddress
				}
			}
		}
	}

}

// readCoreLive fills core version, connection count and session traffic.
func readCoreLive(status *Status, version, connections []byte) {
	if data := version; data != nil {
		var v struct {
			Version string `json:"version"`
		}
		if json.Unmarshal(data, &v) == nil && v.Version != "" {
			status.CoreOnline = true
			status.CoreVersion = v.Version
		}
	}
	if data := connections; data != nil {
		var c struct {
			UploadTotal   int64             `json:"uploadTotal"`
			DownloadTotal int64             `json:"downloadTotal"`
			Connections   []json.RawMessage `json:"connections"`
		}
		if json.Unmarshal(data, &c) == nil {
			status.Connections = len(c.Connections)
			status.SessionUpload = c.UploadTotal
			status.SessionDownload = c.DownloadTotal
		}
	}
}

// TestNodeDelay asks the core to probe a proxy or group now and returns the
// delay in ms (-1 when the probe failed).
func (m Manager) TestNodeDelay(name string) (int, error) {
	q := url.Values{"url": {"https://www.gstatic.com/generate_204"}, "timeout": {"2500"}}
	data, err := m.queryAPI("/proxies/" + url.PathEscape(name) + "/delay?" + q.Encode())
	if err != nil {
		if coreErr, ok := err.(coreAPIError); ok && coreErr.status == 504 {
			return -1, nil
		}
		return 0, fmt.Errorf("Clash 测速失败: %w", err)
	}
	var r struct {
		Delay   int    `json:"delay"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return 0, err
	}
	if r.Delay <= 0 {
		return -1, nil
	}
	return r.Delay, nil
}

// detectTUNInterface finds the active Clash TUN virtual network interface by scanning
// for utun interfaces with IP in the 198.18.0.0/15 range (Clash Meta's TUN subnet).
func detectTUNInterface() (iface, ip string) {
	out, err := exec.Command("ifconfig").Output()
	if err != nil {
		return "", ""
	}
	lines := strings.Split(string(out), "\n")
	currentIface := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		// Interface header: "utun3: flags=..."
		if strings.HasPrefix(line, "utun") && strings.Contains(line, ":") {
			currentIface = strings.SplitN(line, ":", 2)[0]
			continue
		}
		if currentIface != "" && strings.HasPrefix(trimmed, "inet ") {
			fields := strings.Fields(trimmed)
			for i, f := range fields {
				if f == "inet" && i+1 < len(fields) {
					ipStr := fields[i+1]
					if strings.HasPrefix(ipStr, "198.18.") || strings.HasPrefix(ipStr, "198.19.") {
						return currentIface, ipStr
					}
				}
			}
		}
	}
	return "", ""
}
