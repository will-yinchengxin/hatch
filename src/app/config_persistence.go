package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"hatch/core/config"
	"hatch/core/fsutil"
)

// updateConfig keeps the previous committed config visible until the edit is
// durable. Writers queue on configMu while config readers continue using mu.
func (a *App) updateConfig(edit func(*config.Config) error) error {
	return a.updateExternal(func(cfg *config.Config, _ *externalEdit) error { return edit(cfg) })
}

// Side-effecting reads must never use GetConfig's fallback as a write base.
func (a *App) waitConfigReady() error {
	if err := a.waitReady(); err != nil {
		return err
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.configWriteErrorLocked()
}

func (a *App) configWriteErrorLocked() error {
	switch {
	case a.startupPending:
		return fmt.Errorf("Hatch 启动尚未完成")
	case a.startupErr != nil:
		return fmt.Errorf("Hatch 启动失败: %w", a.startupErr)
	case a.shuttingDown || a.forceQuit.Load():
		return fmt.Errorf("Hatch 正在退出")
	case a.ctx != nil && a.ctx.Err() != nil:
		return fmt.Errorf("Hatch 已取消: %w", a.ctx.Err())
	case a.configReadOnly || a.cfg == nil:
		return fmt.Errorf("配置未成功加载，暂停写入")
	case a.recoveryRequired:
		return fmt.Errorf("备份待恢复，暂停写入配置")
	}
	return nil
}

// commitConfig runs with configMu held and next owned by the caller.
func (a *App) commitConfig(next *config.Config) error {
	a.mu.RLock()
	if err := a.configWriteErrorLocked(); err != nil {
		a.mu.RUnlock()
		return err
	}
	// Keep shutdown from crossing the write barrier during the disk commit.
	modulesEpoch := a.modulesEpoch
	err := next.Save()
	a.mu.RUnlock()
	if err != nil {
		return err
	}
	a.mu.Lock()
	if a.modulesEpoch != modulesEpoch {
		next.Modules = a.cfg.Modules
	}
	a.cfg = next
	a.mu.Unlock()
	return nil
}

// externalEdit records only files actually changed by this transaction.
// Writers hold configMu through compensation. Preserve intervening user edits.
type externalEdit struct{ undo []func() error }

func (a *App) updateExternal(edit func(*config.Config, *externalEdit) error) error {
	if err := a.waitReady(); err != nil {
		return err
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	a.mu.RLock()
	blocked := a.configWriteErrorLocked()
	a.mu.RUnlock()
	if blocked != nil {
		return blocked
	}
	cfg := a.GetConfig()
	if err := cfg.ReadOnlyError(); err != nil {
		return err
	}
	var tx externalEdit
	err := edit(cfg, &tx)
	if err == nil {
		err = a.commitConfig(cfg)
	}
	if err == nil || len(tx.undo) == 0 {
		return err
	}
	var rollback error
	for i := len(tx.undo) - 1; i >= 0; i-- {
		rollback = errors.Join(rollback, tx.undo[i]())
	}
	if rollback != nil {
		return errors.Join(err, fmt.Errorf("外部文件回滚失败: %w", rollback))
	}
	return fmt.Errorf("提交失败，已恢复外部文件: %w", err)
}

type fileState struct {
	data       []byte
	mode       os.FileMode
	exists     bool
	isSymlink  bool
	linkTarget string
}

func snapshotFile(path string) (fileState, error) {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		return fileState{exists: true, isSymlink: true, linkTarget: target}, err
	}
	if !fi.Mode().IsRegular() {
		return fileState{}, fmt.Errorf("unsafe file: %s", path)
	}
	data, err := os.ReadFile(path)
	return fileState{data: data, mode: fi.Mode().Perm(), exists: true}, err
}
func (f fileState) equal(g fileState) bool {
	return f.exists == g.exists && f.isSymlink == g.isSymlink && f.linkTarget == g.linkTarget &&
		f.mode == g.mode && bytes.Equal(f.data, g.data)
}

// Hooks and zshrc update the referent via ReplaceFile. LaunchAgent operations
// replace or unlink the directory entry itself and use changeEntry directly.
func (tx *externalEdit) change(path string, apply func() error) error {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		path = real
	}
	return tx.changeEntry(path, apply)
}

func (tx *externalEdit) changeEntry(path string, apply func() error) error {
	before, err := snapshotFile(path)
	if err != nil {
		return err
	}
	applyErr := apply()
	after, err := snapshotFile(path)
	if err != nil {
		return errors.Join(applyErr, fmt.Errorf("无法确认外部文件状态 %s: %w", path, err))
	}
	if !after.equal(before) {
		tx.undo = append(tx.undo, func() error {
			current, err := snapshotFile(path)
			if err != nil {
				return err
			}
			if !current.equal(after) {
				return fmt.Errorf("file changed externally: %s", path)
			}
			if !before.exists {
				return os.Remove(path)
			}
			if before.isSymlink {
				if current.exists {
					if err := os.Remove(path); err != nil {
						return err
					}
				}
				return os.Symlink(before.linkTarget, path)
			}
			return fsutil.AtomicWriteFile(path, before.data, before.mode)
		})
	}
	return applyErr
}
