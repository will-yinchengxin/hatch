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

	"hatch/core/fsutil"
)

func (m Manager) exportBackup(prefix string) (BackupResult, error) {
	clashDir, err := m.DataDir()
	if err != nil {
		return BackupResult{}, err
	}

	clashDir, err = filepath.EvalSymlinks(clashDir)
	if err != nil {
		return BackupResult{}, err
	}
	backupDir, err := m.EnsureBackupDir()
	if err != nil {
		return BackupResult{}, err
	}

	backupDir, err = filepath.EvalSymlinks(backupDir)
	if err != nil {
		return BackupResult{}, err
	}
	stamp := time.Now().Format("20060102-150405.000000000")
	zipPath := filepath.Join(backupDir, prefix+stamp+".zip")
	numFiles := 0
	err = fsutil.AtomicWrite(zipPath, 0o600, func(out io.Writer) error {
		zw := zip.NewWriter(out)
		skipNames := map[string]bool{
			"cache.db": true, "geoip.dat": true, "geosite.dat": true, "Country.mmdb": true,
		}
		err := filepath.WalkDir(clashDir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if path != clashDir && d.IsDir() {
				if d.Name() == "logs" || path == backupDir {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || skipNames[d.Name()] ||
				strings.HasSuffix(d.Name(), ".dat") || strings.HasPrefix(d.Name(), ".hatch-write-") ||
				(filepath.Dir(path) == backupDir && isBackupName(d.Name())) {
				return nil
			}
			rel, err := filepath.Rel(clashDir, path)
			if err != nil {
				return err
			}
			return func() error {
				in, err := os.Open(path)
				if err != nil {
					return err
				}
				defer in.Close()
				entry, err := zw.Create(filepath.ToSlash(rel))
				if err != nil {
					return err
				}
				if _, err := io.Copy(entry, in); err != nil {
					return fmt.Errorf("备份 %s: %w", rel, err)
				}
				numFiles++
				return nil
			}()
		})
		if err != nil {
			return err
		}
		return zw.Close()
	})
	if err != nil {
		return BackupResult{}, err
	}
	fi, err := os.Stat(zipPath)
	if err != nil {
		return BackupResult{}, err
	}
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
		if !f.Mode().IsRegular() || !validBackupPath(name) {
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
	backupNote := ""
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
		backup, err := m.exportBackup("clash-verge-pre-restore-")
		if err != nil {
			return "", fmt.Errorf("无法创建恢复前备份: %w", err)
		}
		backupNote = "；恢复前备份: " + backup.Path
	}

	restored := 0
	for _, f := range r.File {
		name := filepath.Clean(f.Name)
		if !f.Mode().IsRegular() || !validBackupPath(name) {
			continue
		}
		if err := restoreBackupEntry(clashDir, name, f); err != nil {
			return "", fmt.Errorf("恢复 %s 失败（已恢复 %d 个文件%s）: %w", name, restored, backupNote, err)
		}
		restored++
	}
	if restored == 0 {
		return "", fmt.Errorf("备份没有可恢复的文件")
	}

	return fmt.Sprintf("已恢复 %d 个文件%s", restored, backupNote), nil
}

func validBackupPath(name string) bool {
	return name != "." && filepath.IsLocal(name)
}

func restoreBackupEntry(root, name string, entry *zip.File) error {
	dir := root
	for _, part := range strings.Split(filepath.Dir(name), string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		if dir == root {
			continue
		}
		if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("目标目录不可用: %s", dir)
		}
	}
	return fsutil.AtomicWrite(filepath.Join(root, name), 0o600, func(out io.Writer) error {
		in, err := entry.Open()
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(out, in)
		return err
	})
}

func isBackupName(name string) bool {
	return strings.HasPrefix(name, "clash-verge-") && strings.HasSuffix(name, ".zip")
}

// ListBackups reports managed VPN archives with the most recently modified first.
func (m Manager) ListBackups() []BackupInfo {
	backups := []BackupInfo{}
	backupDir, err := m.EnsureBackupDir()
	if err != nil {
		return backups
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return backups
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !isBackupName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		kind := "manual"
		if strings.HasPrefix(entry.Name(), "clash-verge-pre-restore-") {
			kind = "pre-restore"
		}
		backups = append(backups, BackupInfo{
			Path: filepath.Join(backupDir, entry.Name()), Size: info.Size(),
			ModifiedAt: info.ModTime().Unix(), Kind: kind,
		})
	}
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].ModifiedAt == backups[j].ModifiedAt {
			return filepath.Base(backups[i].Path) > filepath.Base(backups[j].Path)
		}
		return backups[i].ModifiedAt > backups[j].ModifiedAt
	})
	return backups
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
	if !isBackupName(base) {
		return fmt.Errorf("非法的备份文件名: %s", base)
	}
	return os.Remove(clean)
}
