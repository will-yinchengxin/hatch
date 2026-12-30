package vpn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"hatch/core/fsutil"

	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

type coreKey struct{ socket, secret string }

var errUntrustedSocket = errors.New("no trusted Mihomo Unix socket")

type coreEndpoint struct {
	key            coreKey
	config, socket os.FileInfo
	client         *http.Client
}

var corePool = struct {
	sync.Mutex
	entries map[string]*coreEndpoint
}{entries: map[string]*coreEndpoint{}}

func sameConfig(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Sys().(*syscall.Stat_t).Ctimespec == b.Sys().(*syscall.Stat_t).Ctimespec
}

func trustedUID(uid uint32) bool { return uid == 0 || int(uid) == os.Geteuid() }

func trustedSocketDir(dir string, isParent bool, mode os.FileMode, uid, gid uint32) bool {
	if !trustedUID(uid) {
		return false
	}
	perm := mode.Perm()
	if perm&0022 == 0 {
		return true
	}
	if isParent {
		return false
	}
	if mode&os.ModeSticky != 0 {
		return true
	}
	// macOS can ship /private/var/run as root:daemon with mode 0775.
	return (dir == "/var/run" || dir == "/private/var/run") &&
		uid == 0 && (gid == 0 || gid == 1) && perm&0002 == 0
}

func trustedSocket(path string) os.FileInfo {
	parent := filepath.Dir(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || fsutil.CheckDirPath(parent) != nil {
		return nil
	}
	for dir := parent; dir != "/"; dir = filepath.Dir(dir) {
		fi, err := os.Stat(dir)
		if err != nil {
			return nil
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || !trustedSocketDir(dir, dir == parent, fi.Mode(), st.Uid, st.Gid) {
			return nil
		}
	}
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode()&os.ModeSocket == 0 {
		return nil
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !trustedUID(st.Uid) {
		return nil
	}
	return fi
}

// Check the connected peer too, before net/http can write any headers.
func dialCore(ctx context.Context, path string, expected os.FileInfo) (net.Conn, error) {
	if expected == nil {
		return nil, fmt.Errorf("untrusted Mihomo socket: %s", path)
	}
	conn, err := (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	raw, err := conn.(*net.UnixConn).SyscallConn()
	trusted := false
	if err == nil {
		err = raw.Control(func(fd uintptr) {
			cred, e := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
			trusted = e == nil && trustedUID(cred.Uid)
		})
	}
	current := trustedSocket(path)
	if err != nil || !trusted || current == nil || !os.SameFile(expected, current) {
		conn.Close()
		return nil, fmt.Errorf("Mihomo socket identity changed")
	}
	return conn, nil
}

func (m Manager) socketCandidates(configured string) []string {
	if len(m.sockets) > 0 {
		return m.sockets
	}
	var candidates []string
	if configured != "" {
		candidates = append(candidates, configured)
	}
	if m.AppDir == "" {
		candidates = append(candidates, fmt.Sprintf("/var/run/clash-verge-service/users/%d/verge-mihomo.sock", os.Getuid()), "/tmp/verge/verge-mihomo.sock")
	}
	return candidates
}

// Each configuration owns one active (socket, secret) pair. Keep discovery
// single-flight so concurrent status requests don't each dial a probe socket.
func (m Manager) coreEndpoint(ctx context.Context, failed *coreEndpoint) (*coreEndpoint, error) {
	var configPath, slot string
	var fi os.FileInfo
	if m.AppDir != "" || len(m.sockets) == 0 {
		dir, err := m.DataDir()
		if err != nil && m.AppDir != "" {
			return nil, err
		}
		if dir != "" {
			configPath = filepath.Join(dir, "clash-verge.yaml")
		}
	}
	slot = configPath
	// Auto discovery and an explicitly pinned instance can refer to the same
	// directory but must never share a cached fallback socket.
	if m.AppDir != "" {
		slot = "explicit:" + configPath
	}
	if len(m.sockets) > 0 {
		slot = "test:" + m.AppDir + "\x00" + strings.Join(m.sockets, "\x00")
	}
	if configPath != "" {
		fi, _ = os.Stat(configPath)
	}
	corePool.Lock()
	defer corePool.Unlock()
	if old := corePool.entries[slot]; old != nil {
		current := trustedSocket(old.key.socket)
		if old != failed && sameConfig(old.config, fi) && old.socket != nil && current != nil && os.SameFile(old.socket, current) {
			return old, nil
		}
		old.client.CloseIdleConnections()
		delete(corePool.entries, slot)
	}
	var cfg struct {
		Socket string `yaml:"external-controller-unix"`
		Secret string `yaml:"secret"`
	}
	if fi != nil {
		if data, err := os.ReadFile(configPath); err == nil {
			if yaml.Unmarshal(data, &cfg) != nil {
				cfg.Socket = ""
				cfg.Secret = ""
			}
		}
	}
	candidates := m.socketCandidates(cfg.Socket)
	var path string
	var socket os.FileInfo
	discoveryErr := errCoreUnreachable
	for _, candidate := range candidates {
		checked := trustedSocket(candidate)
		if checked == nil {
			// A missing socket allows offline validation. An existing but
			// untrusted endpoint must never be treated as an offline core.
			if _, err := os.Lstat(candidate); !os.IsNotExist(err) {
				discoveryErr = errUntrustedSocket
			}
			continue
		}
		if len(candidates) > 1 || len(m.sockets) == 0 {
			c, err := dialCore(ctx, candidate, checked)
			if err != nil {
				var op *net.OpError
				if !errors.As(err, &op) || op.Op != "dial" {
					discoveryErr = errUntrustedSocket
				}
				continue
			}
			c.Close()
		}
		path, socket = candidate, checked
		break
	}
	if socket == nil {
		return nil, discoveryErr
	}
	tr := &http.Transport{MaxIdleConns: 8, MaxIdleConnsPerHost: 8, IdleConnTimeout: 45 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialCore(ctx, path, socket)
		}}
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	endpoint := &coreEndpoint{coreKey{path, cfg.Secret}, fi, socket, client}
	if len(corePool.entries) >= 16 {
		for k, v := range corePool.entries {
			v.client.CloseIdleConnections()
			delete(corePool.entries, k)
			break
		}
	}
	corePool.entries[slot] = endpoint
	return endpoint, nil
}

func (ep *coreEndpoint) invalidate() {
	corePool.Lock()
	defer corePool.Unlock()
	for k, v := range corePool.entries {
		if v == ep {
			delete(corePool.entries, k)
			break
		}
	}
	ep.client.CloseIdleConnections()
}

// queryClashUnixAPI makes a GET request to the Clash core API via Unix socket.
func (m Manager) queryAPI(path string) ([]byte, error) {
	return m.requestAPI(http.MethodGet, path, nil, 3*time.Second)
}

func (m Manager) requestAPI(method, path string, payload map[string]string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return m.requestContext(ctx, method, path, payload)
}

func (m Manager) requestContext(ctx context.Context, method, path string, payload map[string]string) ([]byte, error) {
	data, _, err := m.requestWithEndpoint(ctx, method, path, payload)
	return data, err
}

// Return the endpoint that actually completed the request, including after
// a safe dial retry. Follow-up mutations must not rediscover the controller.
func (m Manager) requestWithEndpoint(ctx context.Context, method, path string, payload map[string]string) ([]byte, *coreEndpoint, error) {
	if method != http.MethodGet {
		defer m.beginStatusChange()()
	}
	var data []byte
	if payload != nil {
		var err error
		data, err = json.Marshal(payload)
		if err != nil {
			return nil, nil, err
		}
	}
	var endpoint *coreEndpoint
	var resp *http.Response
	for attempt := 0; ; attempt++ {
		var err error
		endpoint, err = m.coreEndpoint(ctx, endpoint)
		if err != nil {
			return nil, nil, err
		}
		if method != http.MethodGet {
			invalidateStatusSnapshots("", endpoint.key.socket)
			defer invalidateStatusSnapshots("", endpoint.key.socket)
		}
		resp, err = endpoint.doRequest(ctx, method, path, data)
		if err == nil {
			break
		}
		var op *net.OpError
		// Never replay a mutation whose delivery is ambiguous.
		retry := method == http.MethodGet || errors.As(err, &op) && op.Op == "dial"
		if attempt > 0 || ctx.Err() != nil || !retry {
			endpoint.invalidate()
			return nil, nil, err
		}
	}
	result, err := endpoint.readResponse(resp)
	return result, endpoint, err
}

func (ep *coreEndpoint) doRequest(ctx context.Context, method, path string, data []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ep.key.secret != "" {
		req.Header.Set("Authorization", "Bearer "+ep.key.secret)
	}
	return ep.client.Do(req)
}

func (ep *coreEndpoint) readResponse(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var result struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result)
		return nil, coreAPIError{status: resp.StatusCode, message: result.Message}
	}
	result, err := fsutil.ReadLimited(resp.Body, 32<<20)
	if err != nil {
		ep.invalidate()
	}
	return result, err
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
		if m.AppDir != "" {
			return 0
		}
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
	if m.AppDir != "" {
		return 0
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
	if port == 0 {
		return CurrentIP{Error: fmt.Sprintf("指定的 Clash Verge Rev 数据目录不可用或未配置有效 HTTP 代理端口: %s", m.AppDir)}
	}
	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))

	// Primary: route through Clash HTTP proxy (reflects true exit IP)
	tr := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer tr.CloseIdleConnections()
	proxyClient := &http.Client{Timeout: 7 * time.Second, Transport: tr}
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
