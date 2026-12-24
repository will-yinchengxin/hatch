package app

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"hatch/core/autostart"
	"hatch/core/config"
	"hatch/core/fsutil"
)

func TestConfigSaveDoesNotBlockAppReaders(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "Hatch", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: config.Default()}
	first := make(chan error, 1)
	go func() { first <- a.AddDirectory("/fixture", "", true) }()

	// Opening the FIFO as a writer proves the save reached its disk read.
	var fd int
	deadline := time.Now().Add(3 * time.Second)
	for {
		fd, err = syscall.Open(path, syscall.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			break
		}
		if err != syscall.ENXIO || time.Now().After(deadline) {
			t.Fatalf("save did not reach disk read: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	pipe := os.NewFile(uintptr(fd), path)
	defer func() {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeNamedPipe != 0 {
			_ = os.Remove(path)
		}
		_ = pipe.Close()
	}()
	second := make(chan error, 1)
	go func() { second <- a.SaveAIConfig(config.AIConfig{Model: "fixture-model"}) }()
	read := make(chan *config.Config, 1)
	go func() { read <- a.GetConfig() }()
	select {
	case snapshot := <-read:
		if len(snapshot.Directories) != 0 || snapshot.AI.Model != "" {
			t.Fatalf("uncommitted config visible: %+v", snapshot)
		}
	case <-time.After(time.Second):
		t.Fatal("App.mu held during config disk read")
	}
	if _, err := pipe.WriteString(`{"modules":{"memo":false}}`); err != nil {
		t.Fatal(err)
	}
	if err := pipe.Close(); err != nil {
		t.Fatal(err)
	}
	for _, result := range []chan error{first, second} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("config writer did not finish")
		}
	}
	for _, snapshot := range []*config.Config{a.GetConfig(), loadTestConfig(t)} {
		if len(snapshot.Directories) != 1 || snapshot.AI.Model != "fixture-model" || snapshot.Modules.Memo {
			t.Fatalf("concurrent save lost data: %+v", snapshot)
		}
	}
	if err := os.WriteFile(path, []byte(`{"ai":42}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.RemoveDirectory("/fixture"); err == nil || len(a.GetConfig().Directories) != 1 {
		t.Fatal("failed write published a config change")
	}
}

func loadTestConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestAutoLaunchRollbackRestoresSymlink(t *testing.T) {
	a := runtimeApp(t)
	path := autostart.Path()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(path), "original.plist")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("original.plist", path); err != nil {
		t.Fatal(err)
	}
	cfg := fsutil.AppDataPath("config.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		if err := a.SetAutoLaunchEnabled(enabled); err == nil || !strings.Contains(err.Error(), "已恢复") {
			t.Fatal("expected compensation", err)
		}
		if got, err := os.Readlink(path); err != nil || got != "original.plist" {
			t.Fatalf("link lost: %q %v", got, err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != "original" {
			t.Fatal("referent modified", err)
		}
	}
}
