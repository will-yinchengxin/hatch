package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"hatch/ai/mcp"
	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/core/macos"
	"hatch/workbench/scanner"
	"hatch/workbench/zshrc"
)

// ─── 工作台 · 目录与环境变量 ─────────────────────────────────────────────────

func (a *App) scriptDirectories() []config.Directory {
	a.waitReady()
	a.mu.RLock()
	defer a.mu.RUnlock()
	return slices.Clone(a.cfg.Directories)
}

func (a *App) DiagnoseScriptDir(dirPath string) (scanner.DirDiagnosis, error) {
	dir, err := scanner.ConfiguredDir(dirPath, a.scriptDirectories())
	if err != nil {
		return scanner.DirDiagnosis{}, err
	}
	return scanner.DiagnoseDir(dir)
}

// AddDirectory adds a directory to the config and optionally writes an export to ~/.zshrc.
func (a *App) AddDirectory(path, exportName string, isScriptDir bool) error {
	return a.updateExternal(func(cfg *config.Config, tx *externalEdit) error {
		for _, d := range cfg.Directories {
			if d.Path == path {
				return fmt.Errorf("directory already added: %s", path)
			}
		}
		cfg.Directories = append(cfg.Directories, config.Directory{
			Path:        path,
			IsScriptDir: isScriptDir,
			ExportName:  exportName,
		})

		if exportName != "" {
			upsertExport(cfg, exportName, path)
			if err := tx.syncZshrc(cfg.Exports); err != nil {
				return err
			}
		}
		return nil
	})
}

// RemoveDirectory removes a directory (and its export) from config.
func (a *App) RemoveDirectory(path string) error {
	return a.updateExternal(func(cfg *config.Config, tx *externalEdit) error {
		var kept []config.Directory
		removedExport := ""
		for _, d := range cfg.Directories {
			if d.Path == path {
				removedExport = d.ExportName
			} else {
				kept = append(kept, d)
			}
		}
		cfg.Directories = kept
		// Drop per-script settings of files that lived directly in this directory.
		for p := range cfg.OverrideMeta {
			if filepath.Dir(p) == filepath.Clean(path) {
				delete(cfg.OverrideMeta, p)
			}
		}
		delete(cfg.ScriptOrders, path)

		if removedExport != "" {
			removeExport(cfg, removedExport)
			if err := tx.syncZshrc(cfg.Exports); err != nil {
				return err
			}
		}
		return nil
	})
}

// UpdateDirectoryExport sets (or clears) the export name for an existing directory
// and syncs ~/.zshrc immediately.
func (a *App) UpdateDirectoryExport(dirPath, exportName string) error {
	return a.updateExternal(func(cfg *config.Config, tx *externalEdit) error {
		found := false
		for i, d := range cfg.Directories {
			if d.Path != dirPath {
				continue
			}
			found = true
			if d.ExportName != "" && d.ExportName != exportName {
				removeExport(cfg, d.ExportName)
			}
			cfg.Directories[i].ExportName = exportName
			break
		}
		if !found {
			return fmt.Errorf("directory not found: %s", dirPath)
		}

		if exportName != "" {
			upsertExport(cfg, exportName, dirPath)
		}
		return tx.syncZshrc(cfg.Exports)
	})
}

// SaveExports persists the exports list to config and rewrites the zshrc block.
func (a *App) SaveExports(exports []config.ExportVar) error {
	return a.updateExternal(func(cfg *config.Config, tx *externalEdit) error {
		cfg.Exports = slices.Clone(exports)
		if err := tx.syncZshrc(cfg.Exports); err != nil {
			return err
		}
		return nil
	})
}

// upsertExport records a directory export; directories always join PATH.
func upsertExport(cfg *config.Config, name, value string) {
	for i, e := range cfg.Exports {
		if e.Name == name {
			cfg.Exports[i].Value = value
			cfg.Exports[i].Kind = "path"
			return
		}
	}
	cfg.Exports = append(cfg.Exports, config.ExportVar{Name: name, Value: value, Kind: "path"})
}

func removeExport(cfg *config.Config, name string) {
	var kept []config.ExportVar
	for _, e := range cfg.Exports {
		if e.Name != name {
			kept = append(kept, e)
		}
	}
	cfg.Exports = kept
}

// syncZshrc rebuilds the managed ~/.zshrc block from the staged exports.
func (tx *externalEdit) syncZshrc(exports []config.ExportVar) error {
	defer macos.InvalidateCLICache()
	defer mcp.InvalidateLoginEnv()
	home, err := os.UserHomeDir()
	p := filepath.Join(home, ".zshrc")
	if err != nil {
		return err
	}
	vars := make([]zshrc.Var, 0, len(exports))
	seen := make(map[string]bool, len(exports))
	for _, e := range exports {
		if e.Name == "" || seen[e.Name] {
			continue
		}
		seen[e.Name] = true
		// "~/x" would be single-quoted in the block, so expand it here.
		vars = append(vars, zshrc.Var{Name: e.Name, Value: fsutil.ExpandHome(e.Value), InPath: e.InPath()})
	}
	return tx.change(p, func() error {
		if len(vars) == 0 {
			if err := zshrc.RemoveBlock(p); !os.IsNotExist(err) {
				return err
			}
			return nil
		}
		return zshrc.WriteVars(p, vars)
	})
}
