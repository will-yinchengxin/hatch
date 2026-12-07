package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"hatch/core/macos"
)

type AntigravityRemoteStatus struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
}

var antigravityOperationMu sync.Mutex

// AntigravityRemoteControl runs a fixed daemon command, then queries status.
func AntigravityRemoteControl(ctx context.Context, action string) (AntigravityRemoteStatus, error) {
	if action != "status" && action != "start" && action != "stop" {
		return AntigravityRemoteStatus{}, errors.New("不支持的 Remote Control 操作")
	}
	if !antigravityOperationMu.TryLock() {
		return AntigravityRemoteStatus{}, errors.New("Antigravity CLI 正在执行其他维护操作")
	}
	defer antigravityOperationMu.Unlock()

	path := macos.FindCLI("agy")
	if path == "" {
		return AntigravityRemoteStatus{State: "unavailable", Detail: "未安装 Antigravity CLI"}, nil
	}
	if action != "status" {
		if _, err := runAntigravityCommand(ctx, 45*time.Second, path, "remote-control", action); err != nil {
			return AntigravityRemoteStatus{}, err
		}
	}
	output, err := runAntigravityCommand(ctx, 10*time.Second, path, "remote-control", "status")
	if err != nil {
		return AntigravityRemoteStatus{State: "unavailable", Detail: err.Error()}, nil
	}
	return AntigravityRemoteStatus{State: parseAntigravityRemoteStatus(output), Detail: output}, nil
}

func parseAntigravityRemoteStatus(output string) string {
	for _, line := range strings.Split(output, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		if line == "daemon status: not running" {
			return "stopped"
		}
		if line == "daemon status: running" || strings.HasPrefix(line, "daemon status: running (") {
			return "running"
		}
	}
	return "unavailable"
}

func UpdateAntigravityCLI(ctx context.Context) (string, error) {
	if !antigravityOperationMu.TryLock() {
		return "", errors.New("Antigravity CLI 正在执行其他维护操作")
	}
	defer antigravityOperationMu.Unlock()

	path := macos.FindCLI("agy")
	if path == "" {
		return "", errors.New("请先安装 Antigravity CLI")
	}
	return runAntigravityCommand(ctx, 5*time.Minute, path, "update")
}

func runAntigravityCommand(ctx context.Context, timeout time.Duration, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = time.Second
	data, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(data))
	if ctx.Err() != nil {
		return "", fmt.Errorf("agy %s: %w", strings.Join(args, " "), ctx.Err())
	}
	if err != nil {
		return "", fmt.Errorf("agy %s: %w %s", strings.Join(args, " "), err, output)
	}
	return output, nil
}
