package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"hatch/core/macos"
)

type cliInstaller struct {
	url   string
	shell string
	env   []string
}

var assistantInstallers = map[string]cliInstaller{
	"claude": {url: "https://claude.ai/install.sh", shell: "/bin/bash"},
	"codex": {
		url: "https://chatgpt.com/codex/install.sh", shell: "/bin/sh",
		env: []string{"CODEX_NON_INTERACTIVE=1"},
	},
	"agy": {url: "https://antigravity.google/cli/install.sh", shell: "/bin/bash"},
}

var assistantInstallMu sync.Mutex

type AssistantCLIStatus struct {
	Installed     bool     `json:"installed"`
	Version       string   `json:"version"`
	VPNConnected  bool     `json:"vpnConnected"`
	VPNInterfaces []string `json:"vpnInterfaces"`
}

// AntigravityStatus detects the standalone Google Antigravity CLI (agy).
func AntigravityStatus() AssistantCLIStatus {
	status := AssistantCLIStatus{}
	status.VPNConnected, status.VPNInterfaces = macos.UtunInterfaces()
	if path := macos.FindCLI("agy"); path != "" {
		status.Installed, status.Version = true, macos.CLIVersion(path)
	}
	return status
}

// InstallAssistantCLI runs the official native installer for a missing CLI.
func InstallAssistantCLI(ctx context.Context, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	return installAssistantCLI(ctx, name, runCLIInstaller)
}

func installAssistantCLI(ctx context.Context, name string, install func(context.Context, cliInstaller) error) (string, error) {
	installer, ok := assistantInstallers[name]
	if !ok {
		return "", errors.New("不支持的助手 CLI")
	}
	if !assistantInstallMu.TryLock() {
		return "", errors.New("已有助手 CLI 正在安装")
	}
	defer assistantInstallMu.Unlock()

	path := macos.FindCLI(name)
	if path == "" {
		if err := install(ctx, installer); err != nil {
			return "", err
		}
		macos.InvalidateCLICache()
		path = macos.FindCLI(name)
		if path == "" {
			return "", fmt.Errorf("安装程序已退出，但未找到 %s 可执行文件", name)
		}
	}

	versionCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(versionCtx, path, "--version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	version := strings.TrimSpace(string(out))
	if err != nil {
		return "", fmt.Errorf("%s --version 验证失败: %w", name, err)
	}
	if version == "" {
		return "", fmt.Errorf("%s --version 未返回版本", name)
	}
	return version, nil
}

func runCLIInstaller(ctx context.Context, installer cliInstaller) error {
	dir, err := os.MkdirTemp("", "hatch-cli-install-")
	if err != nil {
		return fmt.Errorf("创建安装临时目录失败: %w", err)
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "install.sh")
	download := exec.CommandContext(ctx, "/usr/bin/curl", "--disable", "--fail", "--silent",
		"--show-error", "--location", "--proto", "=https", "--connect-timeout", "15", "--max-time", "60",
		"--output", script, installer.url)
	if out, err := download.CombinedOutput(); err != nil {
		return cliInstallError(ctx, "下载官方安装脚本失败", err, out)
	}

	cmd := exec.CommandContext(ctx, installer.shell, script)
	cmd.Env = append(cmd.Environ(), installer.env...)
	// The bootstrap scripts can start child downloads. Stop the whole process
	// group on cancellation so a retry cannot overlap a timed-out install.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		return cliInstallError(ctx, "运行官方安装程序失败", err, out)
	}
	return nil
}

func cliInstallError(ctx context.Context, stage string, err error, output []byte) error {
	if ctx.Err() != nil {
		return fmt.Errorf("安装中止: %w", ctx.Err())
	}
	detail := []rune(strings.TrimSpace(string(output)))
	if len(detail) > 500 {
		detail = detail[len(detail)-500:]
	}
	if len(detail) == 0 {
		return fmt.Errorf("%s: %w", stage, err)
	}
	return fmt.Errorf("%s: %s (%w)", stage, string(detail), err)
}
