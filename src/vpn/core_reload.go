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
	"os"
	"strings"
	"time"
)

// ─── Core hot reload ─────────────────────────────────────────────────────────

var errCoreUnreachable = errors.New("Mihomo Unix socket unavailable")

// Only absence permits the rules editor's offline validation path.
func (m Manager) runtimeEndpoint() (*coreEndpoint, error) {
	ep, err := m.coreEndpoint(context.Background(), nil)
	if errors.Is(err, errCoreUnreachable) {
		return nil, nil
	}
	return ep, err
}

// reloadCore replaces the running config via PUT /configs (payload mode). The
// core parses the payload first and keeps the old config when it is invalid.
func (ep *coreEndpoint) reloadCore(payload []byte) error {
	invalidateStatusSnapshots("", ep.key.socket)
	defer invalidateStatusSnapshots("", ep.key.socket)
	// Recheck even an idle connection before sending a configuration or undo.
	if current := trustedSocket(ep.key.socket); current == nil || !os.SameFile(ep.socket, current) {
		return errUntrustedSocket
	}
	body, _ := json.Marshal(map[string]string{"path": "", "payload": string(payload)})
	req, err := http.NewRequest(http.MethodPut, "http://localhost/configs?force=true", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if ep.key.secret != "" {
		req.Header.Set("Authorization", "Bearer "+ep.key.secret)
	}
	ctx, cancel := context.WithTimeout(req.Context(), 15*time.Second)
	defer cancel()
	resp, err := ep.client.Do(req.WithContext(ctx))
	if err != nil {
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			return errCoreUnreachable
		}
		return fmt.Errorf("通知 Clash 内核重载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 == 2 {
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var parsed struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(msg, &parsed) == nil && parsed.Message != "" {
		msg = []byte(parsed.Message)
	}
	return fmt.Errorf("Clash 内核拒绝了新配置，未保存：%s", strings.TrimSpace(string(msg)))
}
