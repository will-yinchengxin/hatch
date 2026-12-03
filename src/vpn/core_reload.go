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
	"strings"
	"time"
)

// ─── Core hot reload ─────────────────────────────────────────────────────────

var errCoreUnreachable = errors.New("clash core unreachable")

// reloadCore replaces the running config via PUT /configs (payload mode). The
// core parses the payload first and keeps the old config when it is invalid.
func reloadCore(socketPath string, payload []byte) error {
	client := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socketPath)
			},
		},
	}
	body, _ := json.Marshal(map[string]string{"path": "", "payload": string(payload)})
	req, err := http.NewRequest(http.MethodPut, "http://localhost/configs?force=true", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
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
