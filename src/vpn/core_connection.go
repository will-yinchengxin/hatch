package vpn

import (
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
	socketPath := m.unixSocketPath()
	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
			},
		},
	}
	resp, err := client.Get("http://localhost" + path)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

// clashHTTPPort reads the HTTP proxy port from the active Clash profile's YAML.
// Falls back to 7890 (Clash default).
func (m Manager) httpPort() int {
	dir, err := m.DataDir()
	if err != nil {
		return 7890
	}

	// Read port from profiles.yaml → current profile file
	data, err := os.ReadFile(filepath.Join(dir, "profiles.yaml"))
	if err != nil {
		return 7890
	}
	var meta struct {
		Current string `yaml:"current"`
		Items   []struct {
			UID  string `yaml:"uid"`
			File string `yaml:"file"`
		} `yaml:"items"`
	}
	if yaml.Unmarshal(data, &meta) != nil {
		return 7890
	}
	for _, item := range meta.Items {
		if item.UID == meta.Current {
			profileData, err := os.ReadFile(filepath.Join(dir, "profiles", item.File))
			if err != nil {
				break
			}
			var cfg struct {
				MixedPort int `yaml:"mixed-port"`
				Port      int `yaml:"port"`
			}
			if yaml.Unmarshal(profileData, &cfg) == nil {
				if cfg.MixedPort > 0 {
					return cfg.MixedPort
				}
				if cfg.Port > 0 {
					return cfg.Port
				}
			}
			break
		}
	}
	return 7890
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
