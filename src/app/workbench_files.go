package app

import (
	"fmt"
	"os"
	"path/filepath"

	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/core/macos"
	"hatch/workbench/diagnostics"
	"hatch/workbench/scanner"
)

// ─── 工作台 · 脚本文件与诊断 ─────────────────────────────────────────────────

// scriptEditorMaxBytes caps what the code editor loads; larger files (or
// binaries such as kubectl) are reported instead of streamed into a textarea.
const scriptEditorMaxBytes = 1 << 20

func (a *App) MakeScriptsExecutable(candidates []scanner.ExecCandidate) (int, error) {
	a.configMu.Lock()
	defer a.configMu.Unlock()
	n, err := scanner.MakeExecutable(a.scriptDirectories(), candidates)
	if n > 0 {
		macos.InvalidateCLICache()
	}
	return n, err
}

func (a *App) CreateSampleScript(dirPath string) (string, error) {
	if err := a.waitConfigReady(); err != nil {
		return "", err
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	var path string
	var err error
	if dirPath == "" {
		a.mu.RLock()
		blocked := a.recoveryRequired
		a.mu.RUnlock()
		if blocked {
			return "", fmt.Errorf("备份待恢复，暂停写入配置")
		}
		cfg := a.GetConfig()
		if err := cfg.ReadOnlyError(); err != nil {
			return "", err
		}
		path, err = scanner.EnsureSampleDir(cfg.Directories, func(dir string) error {
			cfg.Directories = append(cfg.Directories, config.Directory{Path: dir, IsScriptDir: true})
			return a.commitConfig(cfg)
		})
	} else {
		dir, checkErr := scanner.ConfiguredDir(dirPath, a.scriptDirectories())
		if checkErr != nil {
			return "", checkErr
		}
		path, err = scanner.CreateSample(dir)
	}
	if err == nil {
		macos.InvalidateCLICache()
	}
	return path, err
}

// ReadScriptFile returns a script's text for the editor. Binary or oversized
// files come back flagged with empty Content so the UI can show a notice.
func (a *App) ReadScriptFile(path string) (fsutil.TextFile, error) {
	tf, err := fsutil.ReadTextFile(path, scriptEditorMaxBytes)
	if err != nil {
		return fsutil.TextFile{}, err
	}
	if tf.Truncated {
		tf.Content = ""
	}
	return tf, nil
}

// WriteScriptFile writes new content to an existing script file.
func (a *App) WriteScriptFile(path, content string) error {
	if err := os.WriteFile(path, []byte(content), 0755); err != nil {
		return err
	}
	macos.InvalidateCLICache()
	return nil
}

// CreateScriptFile creates a new executable script file inside dirPath.
func (a *App) CreateScriptFile(dirPath, filename, content string) (string, error) {
	if filename == "" || filename != filepath.Base(filename) || filename[0] == '.' {
		return "", fmt.Errorf("文件名不合法: %q", filename)
	}
	fullPath := filepath.Join(dirPath, filename)
	if _, err := os.Stat(fullPath); err == nil {
		return "", fmt.Errorf("文件已存在: %s", fullPath)
	}
	if err := os.WriteFile(fullPath, []byte(content), 0755); err != nil {
		return "", err
	}
	macos.InvalidateCLICache()
	return fullPath, nil
}

// TrashScriptFile moves a script inside a configured script directory to the
// macOS Trash and drops its Hatch metadata. Returns the path in the Trash.
func (a *App) TrashScriptFile(path string) (string, error) {
	return a.trashScriptFile(path, macos.MoveToTrash)
}

func (a *App) trashScriptFile(path string, move func(string) (string, error)) (string, error) {
	if err := a.waitReady(); err != nil {
		return "", err
	}
	a.mu.RLock()
	inside := false
	for _, d := range a.cfg.Directories {
		if d.IsScriptDir && fsutil.IsPathInside(path, d.Path) {
			inside = true
			break
		}
	}
	a.mu.RUnlock()
	if !inside {
		return "", fmt.Errorf("只能删除脚本目录中的文件: %s", path)
	}
	dst, err := move(path)
	if err != nil {
		return "", err
	}
	err = a.updateConfig(func(cfg *config.Config) error {
		macos.InvalidateCLICache()
		delete(cfg.OverrideMeta, path)
		for dir, order := range cfg.ScriptOrders {
			kept := order[:0]
			for _, p := range order {
				if p != path {
					kept = append(kept, p)
				}
			}
			cfg.ScriptOrders[dir] = kept
		}
		return nil
	})
	a.requestSchedules()
	return dst, err
}

// RevealFile selects path in Finder.
func (a *App) RevealFile(path string) error {
	return macos.Reveal(path)
}

// OpenFile opens a file with the system default application (macOS `open`).
func (a *App) OpenFile(path string) error {
	return macos.Open(path)
}

// CheckScriptHealth verifies @hatch.requires deps and @hatch.health URL for one script.
func (a *App) CheckScriptHealth(path string) diagnostics.HealthCheckResult {
	meta, hasOv, scanned, hasScanned := a.scriptMetas(path)
	if hasScanned {
		if !hasOv || len(meta.Requires) == 0 {
			meta.Requires = scanned.Requires
		}
		if !hasOv || meta.HealthURL == "" {
			meta.HealthURL = scanned.HealthURL
		}
	}
	return diagnostics.CheckScript(path, meta)
}

// CheckCommandAvailable checks if a command exists on the login-shell PATH.
func (a *App) CheckCommandAvailable(name string) bool {
	return macos.FindCLI(name) != ""
}

// CheckPathHealth inspects $PATH from a login zsh and reports missing/duplicate dirs.
func (a *App) CheckPathHealth() diagnostics.PathHealth {
	macos.InvalidateCLICache()
	return diagnostics.CheckPath()
}
