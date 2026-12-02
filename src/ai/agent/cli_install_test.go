package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallAssistantCLI(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("PATH", home)
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}

	calls := 0
	install := func(_ context.Context, installer cliInstaller) error {
		calls++
		if installer.url != "https://antigravity.google/cli/install.sh" || installer.shell != "/bin/bash" {
			t.Fatalf("unexpected Antigravity installer: %+v", installer)
		}
		if _, err := installAssistantCLI(ctx, "claude", nil); err == nil {
			t.Fatal("a second install was accepted while the first was running")
		}
		return os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\necho 'agy 1.5.7'\n"), 0o755)
	}

	if _, err := installAssistantCLI(ctx, "../agy", install); err == nil || calls != 0 {
		t.Fatalf("unsupported CLI reached installer: %v, calls=%d", err, calls)
	}

	for range 2 {
		version, err := installAssistantCLI(ctx, "agy", install)
		if err != nil || version != "agy 1.5.7" {
			t.Fatalf("version = %q, error = %v", version, err)
		}
	}
	if calls != 1 {
		t.Fatalf("installer called %d times for one missing CLI", calls)
	}

	status := AntigravityStatus()
	if !status.Installed || status.Version != "agy 1.5.7" {
		t.Fatalf("installed outside PATH but status = %+v", status)
	}
}

func TestInstallAssistantCLIFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", home)
	t.Setenv("PATH", home)
	ctx := context.Background()
	downloadErr := errors.New("download failed")
	_, err := installAssistantCLI(ctx, "claude", func(context.Context, cliInstaller) error {
		return downloadErr
	})
	if !errors.Is(err, downloadErr) {
		t.Fatalf("expected installer error, got %v", err)
	}

	_, err = installAssistantCLI(ctx, "claude", func(context.Context, cliInstaller) error {
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "claude") {
		t.Fatalf("expected error when installer leaves no executable, got %v", err)
	}
}

func TestInstallAssistantCLIRejectsBrokenVersion(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := installAssistantCLI(context.Background(), "codex", func(context.Context, cliInstaller) error {
		t.Fatal("installer was called for an existing executable")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "--version") {
		t.Fatalf("expected version check error, got %v", err)
	}
}
