package scanner

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"hatch/core/config"
)

func TestDiagnosisMissingAndUntrustedEntries(t *testing.T) {
	dir := t.TempDir()
	if got, err := DiagnoseDir(filepath.Join(dir, "missing")); err != nil || got.Exists || got.NonExecFiles == nil || got.SubdirSample == nil {
		t.Fatal("missing directory", got, err)
	}
	marker := filepath.Join(dir, "marker")
	writeScript(t, dir, "no-run.sh", "#!/bin/sh\ntouch "+marker+"\n")
	if err := os.WriteFile(filepath.Join(dir, "binary.sh"), []byte{0, 1}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", filepath.Join(dir, "dangling.sh")); err != nil {
		t.Fatal(err)
	}
	got, err := DiagnoseDir(dir)
	if err != nil || got.TotalFiles != 2 || len(got.NonExecFiles) != 0 {
		t.Fatal("unsafe execute suggestion", got, err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("diagnosis executed script")
	}
}

func TestChmodRejectsReplacement(t *testing.T) {
	dir := t.TempDir()
	dirs := []config.Directory{{Path: dir, IsScriptDir: true}}
	path := filepath.Join(dir, "original.sh")
	if err := os.WriteFile(path, []byte("echo yes"), 0600); err != nil {
		t.Fatal(err)
	}
	diag, err := DiagnoseDir(dir)
	if err != nil || len(diag.NonExecCandidates) != 1 {
		t.Fatal(diag, err)
	}
	// Simulate a JS decode/encode including its floating-point numbers.
	wire, _ := json.Marshal(diag.NonExecCandidates)
	var js any
	if err := json.Unmarshal(wire, &js); err != nil {
		t.Fatal(err)
	}
	wire, _ = json.Marshal(js)
	var batch []ExecCandidate
	if err := json.Unmarshal(wire, &batch); err != nil || batch[0] != diag.NonExecCandidates[0] {
		t.Fatal("lost identity", err)
	}
	reject := func(c ExecCandidate) {
		t.Helper()
		if n, err := MakeExecutable(dirs, []ExecCandidate{batch[0], c}); err == nil || n != 0 {
			t.Fatal("accepted", c, n, err)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("changed file", err)
		}
	}
	for _, field := range []string{"dev", "ino", "size", "time"} {
		c := batch[0]
		switch field {
		case "dev":
			c.Dev++
		case "ino":
			c.Ino++
		case "size":
			c.Size++
		case "time":
			c.ModTimeUnixNano++
		}
		reject(c)
	}
	for _, name := range []string{"other", "data.json", ".hidden.sh", "binary.sh", "sub/file.sh"} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		data := "#!/bin/sh"
		if name == "other" {
			data = "not a script"
		}
		if name == "binary.sh" {
			data = "\x00"
		}
		if err := os.WriteFile(p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		var st unix.Stat_t
		if err := unix.Stat(p, &st); err != nil {
			t.Fatal(err)
		}
		reject(identity(p, st))
	}
	if err := os.Link(path, filepath.Join(dir, "hard.sh")); err != nil {
		t.Fatal(err)
	}
	reject(batch[0])
	if d, err := DiagnoseDir(dir); err != nil || len(d.NonExecCandidates) != 0 {
		t.Fatal(d, err)
	}
	if err := os.Remove(filepath.Join(dir, "hard.sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	reject(batch[0])
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("echo yes"), 0600); err != nil {
		t.Fatal(err)
	}
	reject(batch[0])
}

func TestSamplePinnedParentAndCleanup(t *testing.T) {
	home, outside := t.TempDir(), t.TempDir()
	path := filepath.Join(home, "scripts")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	pinned, err := pinDir(path)
	if err != nil {
		t.Fatal(err)
	}
	defer pinned.Close()
	if err := os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if _, err := DiagnoseDir(path); err == nil {
		t.Fatal("diagnosed redirected parent")
	}
	if _, err := CreateSample(path); err == nil {
		t.Fatal("used redirected parent")
	}
	fail := errors.New("write failed")
	_, err = createSampleAt(pinned, func(f *os.File) error {
		if _, err := f.WriteString("partial"); err != nil {
			t.Fatal(err)
		}
		return fail
	}, nil)
	if !errors.Is(err, fail) {
		t.Fatal(err)
	}
	for _, dir := range []string{outside, path + ".original"} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatal(entries, err)
		}
	}
	replacement := filepath.Join(path+".original", "hello-hatch.sh")
	_, err = createSampleAt(pinned, func(f *os.File) error {
		if err := os.Rename(replacement, replacement+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(replacement, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		return fail
	}, nil)
	if data, readErr := os.ReadFile(replacement); !errors.Is(err, fail) || readErr != nil || string(data) != "keep" {
		t.Fatal(err, readErr)
	}
}
