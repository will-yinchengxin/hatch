// Package datadir describes every on-disk location Hatch writes to, measures
// them for the AI → 数据 page, and cleans up the generated ones.
package datadir

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"hatch/core/macos"
)

// PIDDir is where service-type scripts keep their PID files.
const PIDDir = "/tmp/hatch"

// ServicePIDPath disambiguates scripts sharing a basename, including old caches.
func ServicePIDPath(script string) string {
	path, err := filepath.Abs(script)
	if err != nil {
		path = filepath.Clean(script)
	}
	hash := sha256.Sum256([]byte(path))
	base := filepath.Base(path)
	if len(base) > 220 {
		base = "service"
	}
	return filepath.Join(PIDDir, fmt.Sprintf("%s-%x.pid", base, hash[:12]))
}

// Entry describes one user-data location managed by Hatch.
type Entry struct {
	Key         string `json:"key"`   // stable id: config / traces / runs / skills / pids / backups
	Label       string `json:"label"` // human-readable
	Path        string `json:"path"`  // absolute path
	Exists      bool   `json:"exists"`
	IsDir       bool   `json:"isDir"`
	TotalBytes  int64  `json:"totalBytes"`
	FileCount   int    `json:"fileCount"`
	OldestUnix  int64  `json:"oldestUnix"` // mtime of oldest file (0 if none)
	NewestUnix  int64  `json:"newestUnix"`
	Cleanable   bool   `json:"cleanable"`   // whether CleanupDataDir(key) does something
	Description string `json:"description"` // what's stored here
}

// Locations are the configurable directories the inventory needs.
type Locations struct {
	HatchDir  string // ~/Library/Application Support/Hatch
	TraceDir  string
	RunsDir   string
	SkillsDir string
	MemoFiles string
}

// Inventory lists and measures every location Hatch writes to.
func Inventory(loc Locations) []Entry { return InventoryContext(context.Background(), loc) }

func InventoryContext(ctx context.Context, loc Locations) []Entry {
	home, _ := os.UserHomeDir()
	entries := []Entry{
		{Key: "config", Label: "主配置", Path: filepath.Join(loc.HatchDir, "config.json"),
			Description: "Hatch 全局配置：目录列表、AI provider、prompt 模板、自定义 env、界面模块开关等。"},
		{Key: "store", Label: "脚本元信息缓存", Path: filepath.Join(loc.HatchDir, "scripts.json"),
			Description: "脚本扫描结果的本地缓存，下次启动可秒开。"},
		{Key: "traces", Label: "AI 调用日志 (JSONL)", Path: loc.TraceDir, Cleanable: true,
			Description: "每次 AI 调用的 system/user prompt + response。按日期切片，自动按 AI.traceRetainDays 清理。"},
		{Key: "runs", Label: "脚本运行历史", Path: loc.RunsDir, Cleanable: true,
			Description: "每次脚本执行的完整输出 + 元数据。受 Retention.runsRetainDays / runsKeepPerName 限制。"},
		{Key: "skills", Label: "Skills 主仓库", Path: loc.SkillsDir,
			Description: "Hatch 维护的 SKILL.md 主仓库。同步到 ~/.claude/skills 和 ~/.codex/skills。"},
		{Key: "memo-files", Label: "备忘录附件", Path: loc.MemoFiles, Cleanable: true,
			Description: "备忘录托管的图片和文件附件。受 Memo.retainDays / autoCleanup 限制。"},
		{Key: "pids", Label: "Service PID 文件", Path: PIDDir, Cleanable: true,
			Description: "service 类脚本运行时的 PID 文件。停止后会自动清理，stale 文件可手动清理。"},
		// backups live on Desktop, user manages them
		{Key: "backups", Label: "备份导出", Path: filepath.Join(home, "Desktop"),
			Description: "ExportBackup 默认输出目录（~/Desktop/hatch-backup-*.zip）。"},
	}
	for i := range entries {
		if ctx.Err() != nil {
			break
		}
		statContext(ctx, &entries[i])
	}
	return entries
}

func stat(e *Entry) { statContext(context.Background(), e) }

func statContext(ctx context.Context, e *Entry) {
	fi, err := os.Stat(e.Path)
	if err != nil {
		return
	}
	e.Exists = true
	e.IsDir = fi.IsDir()
	if !e.IsDir {
		e.TotalBytes = fi.Size()
		e.FileCount = 1
		e.OldestUnix = fi.ModTime().Unix()
		e.NewestUnix = fi.ModTime().Unix()
		return
	}
	visit := func(path string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		e.FileCount++
		e.TotalBytes += info.Size()
		mt := info.ModTime().Unix()
		if e.OldestUnix == 0 || mt < e.OldestUnix {
			e.OldestUnix = mt
		}
		if mt > e.NewestUnix {
			e.NewestUnix = mt
		}
		return nil
	}
	if e.Key == "backups" {
		entries, _ := os.ReadDir(e.Path)
		for _, d := range entries {
			if ctx.Err() != nil {
				return
			}
			if d.Type().IsRegular() && strings.HasPrefix(d.Name(), "hatch-backup-") && strings.HasSuffix(d.Name(), ".zip") {
				_ = visit(d.Name(), d, nil)
			}
		}
		return
	}
	_ = filepath.WalkDir(e.Path, visit)
}

// CleanRunHistory deletes every archived run log/record under runsDir.
func CleanRunHistory(runsDir string) string {
	count := 0
	_ = filepath.WalkDir(runsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".log") || strings.HasSuffix(path, ".json") {
			if os.Remove(path) == nil {
				count++
			}
		}
		return nil
	})
	return fmt.Sprintf("脚本运行历史已清理 %d 个文件。", count)
}

// PIDLock coordinates managers sharing a PID file with stale-file cleanup.
var pidLocks [64]sync.Mutex

func PIDLock(path string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(filepath.Clean(path)))
	return &pidLocks[h.Sum32()%uint32(len(pidLocks))]
}

// CheckPIDDir prevents following a planted symlink in the shared /tmp directory.
func CheckPIDDir(dir string) error {
	if strings.HasPrefix(dir, PIDDir+"/") {
		if err := CheckPIDDir(filepath.Dir(dir)); err != nil {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return fmt.Errorf("unsafe PID directory: %s", dir)
	}
	return nil
}

// EnsurePIDDir checks each parent before creating nested custom PID paths.
func EnsurePIDDir(dir string) error {
	if strings.HasPrefix(dir, PIDDir+"/") {
		if err := EnsurePIDDir(filepath.Dir(dir)); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	if err := CheckPIDDir(dir); err != nil {
		return err
	}
	return os.Chmod(dir, 0700)
}

// CleanStalePIDs preserves groups whose leader has exited.
func CleanStalePIDs() string {
	return cleanStalePIDs(PIDDir)
}

func cleanStalePIDs(dir string) string {
	if err := CheckPIDDir(dir); err != nil {
		if os.IsNotExist(err) {
			return "PID 目录不存在，无需清理。"
		}
		return err.Error()
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "PID 目录不存在，无需清理。"
	}
	removed := 0
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".pid") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		lock := PIDLock(path)
		if !lock.TryLock() {
			continue
		}
		data, err := macos.ReadPIDFile(path)
		if err == nil {
			pid, _ := macos.ParsePID(string(data))
			if !macos.ProcessGroupAlive(pid) && os.Remove(path) == nil {
				removed++
			}
		}
		lock.Unlock()
	}
	return fmt.Sprintf("Stale PID 文件已清理 %d 个。", removed)
}
