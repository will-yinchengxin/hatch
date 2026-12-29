package scanner

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"hatch/core/config"
	"hatch/core/datadir"
	"hatch/core/fsutil"
)

// ignoredExts are file extensions we never treat as scripts.
var ignoredExts = map[string]bool{
	".md": true, ".txt": true, ".log": true, ".json": true,
	".yaml": true, ".yml": true, ".toml": true, ".ini": true,
	".png": true, ".jpg": true, ".gif": true, ".svg": true,
	".woff2": true, ".woff": true, ".css": true, ".html": true,
}

// ScanDir walks dir and returns a ScriptMeta for every executable file found.
// overrides is applied last so users can correct auto-detected metadata.
func ScanDir(dir string, overrides map[string]config.ScriptMeta) ([]config.ScriptMeta, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var scripts []config.ScriptMeta
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ignoredExts[ext] {
			continue
		}

		fullPath := filepath.Join(dir, name)
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		meta, _, ok := readScript(fullPath, false, !isExecutable(info) && !scriptExtension(name))
		if !ok {
			continue
		}

		meta = finishMeta(meta, fullPath, name, info)

		if ov, ok := overrides[fullPath]; ok {
			meta = mergeOverride(meta, ov)
		}

		scripts = append(scripts, meta)
	}

	return scripts, nil
}

// AuthorizedScript uses the same flat-directory and script rules as ScanDir.
// Never follow a link supplied by an imported cache or a replaced script.
func AuthorizedScript(path string, dirs []config.Directory) bool {
	if !filepath.IsAbs(path) || path != filepath.Clean(path) || strings.TrimSpace(path) != path {
		return false
	}
	name, dir := filepath.Base(path), filepath.Dir(path)
	if strings.HasPrefix(name, ".") || ignoredExts[strings.ToLower(filepath.Ext(name))] {
		return false
	}
	for _, d := range dirs {
		if d.IsScriptDir && filepath.Clean(d.Path) == dir && fsutil.CheckDirPath(dir) == nil {
			fi, err := os.Lstat(path)
			return err == nil && fi.Mode().IsRegular() && (isExecutable(fi) || isScript(name, path))
		}
	}
	return false
}

// HeaderSchedule reads the original schedule without applying user overrides.
func HeaderSchedule(path string) string {
	meta, _ := parseHatchAnnotations(path)
	return meta.Schedule
}

// buildMeta constructs ScriptMeta using the three-tier fallback:
//  1. @hatch.* annotations in the file header
//  2. service pattern + first header comment (sets Desc if still empty)
//  3. sensible defaults
func buildMeta(path, name string, info os.FileInfo) config.ScriptMeta {
	meta, _ := readMetadata(path, false)
	return finishMeta(meta, path, name, info)
}

func finishMeta(meta config.ScriptMeta, path, name string, info os.FileInfo) config.ScriptMeta {
	meta.Path = path
	meta.UpdatedAt = info.ModTime().Unix()

	if meta.Name == "" {
		meta.Name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	if meta.Type == "" {
		meta.Type = config.TypeOneshot
	}

	if meta.Type == config.TypeService && meta.PidFile == "" {
		meta.PidFile = datadir.ServicePIDPath(meta.Path)
	}

	return meta
}

// isExecutable returns true when the file has any execute bit set.
func isExecutable(info os.FileInfo) bool {
	return info.Mode()&0o111 != 0
}

func scriptExtension(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".sh", ".bash", ".zsh", ".py", ".rb", ".js":
		return true
	}
	return false
}

// isScript returns true for known script extensions even if not +x.
func isScript(name, path string) bool {
	if scriptExtension(name) {
		return true
	}
	// Check shebang
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 4)
	n, _ := f.Read(buf)
	return n >= 2 && buf[0] == '#' && buf[1] == '!'
}

// mergeOverride applies non-zero fields from ov onto base.
func mergeOverride(base, ov config.ScriptMeta) config.ScriptMeta {
	if ov.Name != "" {
		base.Name = ov.Name
	}
	if ov.Desc != "" {
		base.Desc = ov.Desc
	}
	if ov.Type != "" {
		base.Type = ov.Type
	}
	if len(ov.Commands) > 0 {
		base.Commands = ov.Commands
	}
	if ov.PidFile != "" {
		base.PidFile = ov.PidFile
	}
	if ov.Args != nil {
		base.Args = ov.Args
	}
	if len(ov.Presets) > 0 {
		base.Presets = ov.Presets
	}
	if len(ov.Tags) > 0 {
		base.Tags = ov.Tags
	}
	if len(ov.Env) > 0 {
		base.Env = ov.Env
	}
	if ov.NotifyOnDone {
		base.NotifyOnDone = true
	}
	if ov.ScheduleOverride || ov.Schedule != "" {
		base.Schedule = ov.Schedule
	}
	if len(ov.Requires) > 0 {
		base.Requires = ov.Requires
	}
	if ov.HealthURL != "" {
		base.HealthURL = ov.HealthURL
	}
	if len(ov.PreScripts) > 0 {
		base.PreScripts = ov.PreScripts
	}
	base.Favorite = ov.Favorite
	// Preserve runtime fields from base
	base.LastRunAt = ov.LastRunAt
	return base
}
