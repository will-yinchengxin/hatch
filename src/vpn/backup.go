package vpn

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func (m Manager) exportBackup(prefix string) (BackupResult, error) {
	clashDir, err := m.DataDir()
	if err != nil {
		return BackupResult{}, err
	}

	backupDir, err := m.EnsureBackupDir()
	if err != nil {
		return BackupResult{}, err
	}

	stamp := time.Now().Format("20060102-150405")
	zipPath := filepath.Join(backupDir, prefix+stamp+".zip")

	f, err := os.Create(zipPath)
	if err != nil {
		return BackupResult{}, err
	}
	defer f.Close()

	zw := zip.NewWriter(f)
	numFiles := 0

	skipNames := map[string]bool{
		"cache.db": true, "geoip.dat": true, "geosite.dat": true, "Country.mmdb": true,
	}

	err = filepath.WalkDir(clashDir, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "logs" {
				return filepath.SkipDir
			}
			return nil
		}
		if skipNames[d.Name()] || strings.HasSuffix(d.Name(), ".dat") {
			return nil
		}
		rel, _ := filepath.Rel(clashDir, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		w, err := zw.Create(rel)
		if err != nil {
			return err
		}
		_, _ = w.Write(data)
		numFiles++
		return nil
	})
	if err != nil {
		return BackupResult{}, err
	}

	if err := zw.Close(); err != nil {
		return BackupResult{}, err
	}
	fi, _ := f.Stat()
	return BackupResult{Path: zipPath, Size: fi.Size(), NumFiles: numFiles}, nil
}

// ExportVPNBackup zips the Clash Verge Rev config directory.
func (m Manager) ExportBackup() (BackupResult, error) {
	return m.exportBackup("clash-verge-")
}

// PreviewVPNBackup inspects a backup zip before restore, without writing files.
func (m Manager) PreviewBackup(zipPath string) (BackupPreview, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return BackupPreview{}, fmt.Errorf("打开 zip 失败: %w", err)
	}
	defer r.Close()

	preview := BackupPreview{Path: zipPath}
	keySet := map[string]bool{}
	hasConfig := false
	hasProfilesDir := false
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := filepath.Clean(f.Name)
		if name == "." || strings.HasPrefix(name, ".."+string(os.PathSeparator)) || filepath.IsAbs(name) {
			preview.Warnings = append(preview.Warnings, "跳过可疑路径: "+f.Name)
			continue
		}
		preview.NumFiles++
		switch name {
		case "verge.yaml", "profiles.yaml", "config.yaml", "dns_config.yaml", "clash-verge.yaml":
			keySet[name] = true
			hasConfig = true
		default:
			if strings.HasPrefix(name, "profiles"+string(os.PathSeparator)) {
				hasProfilesDir = true
			}
		}
	}
	for name := range keySet {
		preview.KeyFiles = append(preview.KeyFiles, name)
	}
	sort.Strings(preview.KeyFiles)
	if !keySet["profiles.yaml"] {
		preview.Warnings = append(preview.Warnings, "未发现 profiles.yaml，恢复后可能没有订阅列表。")
	}
	if !hasProfilesDir {
		preview.Warnings = append(preview.Warnings, "未发现 profiles/ 目录，恢复后可能缺少订阅内容。")
	}
	preview.Valid = preview.NumFiles > 0 && (hasConfig || hasProfilesDir)
	if !preview.Valid {
		preview.Warnings = append(preview.Warnings, "这不像 Clash Verge Rev 配置备份。")
	}
	return preview, nil
}

// ImportVPNBackup restores Clash Verge Rev configs from a backup zip.
func (m Manager) ImportBackup(zipPath string) (string, error) {
	clashDir, err := m.DataDir()
	canBackupCurrent := err == nil
	preRestoreBackup := ""
	if err != nil {
		clashDir = DefaultAppDir()
		if mkErr := os.MkdirAll(clashDir, 0o755); mkErr != nil {
			return "", fmt.Errorf("无法创建目标目录: %w", mkErr)
		}
	}

	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("打开 zip 失败: %w", err)
	}
	defer r.Close()

	if canBackupCurrent {
		if r, backupErr := m.exportBackup("clash-verge-pre-restore-"); backupErr == nil {
			preRestoreBackup = r.Path
		}
	}

	restored := 0
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		dest := filepath.Join(clashDir, f.Name)
		cleanRoot := filepath.Clean(clashDir)
		cleanDest := filepath.Clean(dest)
		if cleanDest != cleanRoot && !strings.HasPrefix(cleanDest, cleanRoot+string(os.PathSeparator)) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			continue
		}
		if err := os.WriteFile(dest, data, 0o644); err != nil {
			continue
		}
		restored++
	}

	if preRestoreBackup != "" {
		return fmt.Sprintf("已恢复 %d 个文件；恢复前备份: %s", restored, preRestoreBackup), nil
	}
	return fmt.Sprintf("已恢复 %d 个文件", restored), nil
}

// ListVPNBackups returns paths of all clash-verge-*.zip backups, newest first.
func (m Manager) ListBackups() []string {
	backupDir, err := m.EnsureBackupDir()
	if err != nil {
		return []string{}
	}

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return []string{}
	}

	paths := []string{} // empty JSON array, not null, for the frontend
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "clash-verge-") && strings.HasSuffix(e.Name(), ".zip") {
			paths = append(paths, filepath.Join(backupDir, e.Name()))
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(paths)))
	return paths
}

// DeleteVPNBackup removes a single clash-verge-*.zip backup from the managed
// backup directory. Refuses paths outside that dir or with an unexpected name.
func (m Manager) DeleteBackup(zipPath string) error {
	backupDir, err := m.EnsureBackupDir()
	if err != nil {
		return err
	}
	clean := filepath.Clean(zipPath)
	if filepath.Dir(clean) != filepath.Clean(backupDir) {
		return fmt.Errorf("只能删除备份目录内的文件")
	}
	base := filepath.Base(clean)
	if !strings.HasPrefix(base, "clash-verge-") || !strings.HasSuffix(base, ".zip") {
		return fmt.Errorf("非法的备份文件名: %s", base)
	}
	return os.Remove(clean)
}
