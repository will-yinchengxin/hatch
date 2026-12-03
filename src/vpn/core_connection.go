package vpn

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// unixSocketPath returns the first reachable core socket. In service mode
// Clash Verge Rev runs the core as root with its socket under
// /var/run/clash-verge-service/users/<uid>/, and the external-controller-unix
// in clash-verge.yaml is then stale, so every candidate is probed.
func (m Manager) unixSocketPath() string {
	if len(m.sockets) > 0 {
		return m.sockets[0]
	}
	var candidates []string
	if dir, _ := m.DataDir(); dir != "" {
		if data, err := os.ReadFile(filepath.Join(dir, "clash-verge.yaml")); err == nil {
			var cfg struct {
				ExternalControllerUnix string `yaml:"external-controller-unix"`
			}
			if yaml.Unmarshal(data, &cfg) == nil && cfg.ExternalControllerUnix != "" {
				candidates = append(candidates, cfg.ExternalControllerUnix)
			}
		}
	}
	candidates = append(candidates,
		fmt.Sprintf("/var/run/clash-verge-service/users/%d/verge-mihomo.sock", os.Getuid()),
		"/tmp/verge/verge-mihomo.sock")
	for _, p := range candidates {
		if conn, err := net.DialTimeout("unix", p, 300*time.Millisecond); err == nil {
			conn.Close()
			return p
		}
	}
	return candidates[0]
}

// queryClashUnixAPI makes a GET request to the Clash core API via Unix socket.
func (m Manager) queryAPI(path string) ([]byte, error) {
	return m.requestAPI(http.MethodGet, path, nil, 3*time.Second)
}

func (m Manager) requestAPI(method, path string, payload map[string]string, timeout time.Duration) ([]byte, error) {
	socketPath := m.unixSocketPath()
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, "http://localhost"+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var result struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result)
		return nil, coreAPIError{status: resp.StatusCode, message: result.Message}
	}
	return io.ReadAll(resp.Body)
}

type coreAPIError struct {
	status  int
	message string
}

func (e coreAPIError) Error() string {
	if e.message == "" {
		return fmt.Sprintf("Mihomo 返回 HTTP %d", e.status)
	}
	return fmt.Sprintf("Mihomo 返回 HTTP %d：%s", e.status, e.message)
}

// httpPort prefers Verge's generated runtime, then settings and subscription.
func (m Manager) httpPort() int {
	dir, err := m.DataDir()
	if err != nil {
		return 7890
	}

	if port := readProxyPort(filepath.Join(dir, "clash-verge.yaml")); port != 0 {
		return port
	}
	if port := readProxyPort(filepath.Join(dir, "verge.yaml")); port != 0 {
		return port
	}

	if _, profiles, err := m.readProfilesMeta(); err == nil && profiles.Current != "" {
		item, found := profiles.find(profiles.Current)
		if found && item.File != "" && safeProfilePath(item.File) {
			if port := readProxyPort(filepath.Join(dir, "profiles", item.File)); port != 0 {
				return port
			}
		}
	}
	return 7890
}

func readProxyPort(path string) int {
	var cfg struct {
		VergeMixed int `yaml:"verge_mixed_port"`
		Mixed      int `yaml:"mixed-port"`
		HTTP       int `yaml:"port"`
	}
	if data, err := os.ReadFile(path); err == nil && yaml.Unmarshal(data, &cfg) == nil {
		for _, port := range []int{cfg.VergeMixed, cfg.Mixed, cfg.HTTP} {
			if port > 0 && port <= 65535 {
				return port
			}
		}
	}
	return 0
}

// GetVPNCurrentIP fetches the real exit IP and geolocation via ipinfo.io,
// routing through Clash's HTTP proxy so the result reflects the actual VPN exit.
func (m Manager) CurrentIP() CurrentIP {
	port := m.httpPort()
	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))

	// Primary: route through Clash HTTP proxy (reflects true exit IP)
	proxyClient := &http.Client{
		Timeout: 7 * time.Second,
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}
	result, err := fetchIPInfo(proxyClient)
	if err == nil {
		result.Source = "clash"
		return result
	}

	// Fallback: direct (works for TUN mode where all traffic is captured)
	directClient := &http.Client{Timeout: 7 * time.Second}
	result, err = fetchIPInfo(directClient)
	if err != nil {
		return CurrentIP{Error: err.Error()}
	}
	result.Source = "system"
	return result
}

func fetchIPInfo(client *http.Client) (CurrentIP, error) {
	req, _ := http.NewRequest("GET", "https://ipinfo.io/json", nil)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return CurrentIP{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return CurrentIP{}, fmt.Errorf("IP 查询服务返回 HTTP %d", resp.StatusCode)
	}

	var result CurrentIP
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&result); err != nil {
		return CurrentIP{}, err
	}
	if net.ParseIP(result.IP) == nil {
		return CurrentIP{}, fmt.Errorf("IP 查询服务未返回有效地址")
	}
	return result, nil
}
