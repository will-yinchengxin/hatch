package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hatch/core/config"
	"hatch/core/fsutil"
	"hatch/core/macos"
	"hatch/memo"
)

// ─── ✓ 备忘录 · 待办、提醒与附件 ─────────────────────────────────────────────
//
// Reminders are in-process timers: they only fire while Hatch is running and
// emit "memo:reminder" plus a best-effort macOS banner/sound.

func (a *App) ensureMemoStore() (*memo.Store, error) {
	if err := a.waitReady(); err != nil {
		return nil, err
	}
	a.memoMu.Lock()
	defer a.memoMu.Unlock()
	if a.memoStore != nil {
		return a.memoStore, nil
	}
	st, err := memo.New(memo.DefaultStorePath())
	a.memoStore = st
	if err != nil {
		return nil, err
	}
	return st, nil
}

// memoFilesDir is the managed attachment directory (config or default).
func (a *App) memoFilesDir() string {
	a.waitReady()
	a.mu.RLock()
	dir := ""
	if a.cfg != nil {
		dir = strings.TrimSpace(a.cfg.Memo.FilesDir)
	}
	a.mu.RUnlock()
	return resolvedMemoFilesDir(dir)
}

func resolvedMemoFilesDir(dir string) string {
	if dir := strings.TrimSpace(dir); dir != "" {
		return filepath.Clean(fsutil.ExpandHome(dir))
	}
	return memo.DefaultFilesDir()
}

func (a *App) GetMemoDashboard() memo.Dashboard {
	st, err := a.ensureMemoStore()
	if err != nil {
		return memo.Dashboard{}
	}
	return st.BuildDashboard(time.Now())
}

// ListMemos returns memos by date desc, then most recently updated.
func (a *App) ListMemos() ([]memo.Item, error) {
	st, err := a.ensureMemoStore()
	if err != nil {
		return nil, err
	}
	return st.SortedMemos(), nil
}

// SaveMemo fills defaults, saves and (re)schedules the reminder.
func (a *App) SaveMemo(item memo.Item) (memo.Item, error) {
	st, err := a.ensureMemoStore()
	if err != nil {
		return memo.Item{}, err
	}
	saved, err := st.SaveMemo(memo.PrepareItem(item, time.Now()))
	if err != nil {
		return memo.Item{}, err
	}
	a.memoReminders.Schedule(st, saved.ID, a.memoReminderCallback(st))
	return saved, nil
}

// DeleteMemo removes a memo, its reminder and its managed attachment files.
func (a *App) DeleteMemo(id string) error {
	st, err := a.ensureMemoStore()
	if err != nil {
		return err
	}
	_, ok, err := st.DeleteMemoFiles(id, a.memoFilesDir())
	if ok {
		a.memoReminders.Schedule(st, id, a.memoReminderCallback(st))
	}
	return err
}

func (a *App) MarkMemoDone(id string, done bool) (memo.Item, error) {
	st, err := a.ensureMemoStore()
	if err != nil {
		return memo.Item{}, err
	}
	saved, err := st.UpdateMemo(id, func(item *memo.Item) error {
		item.Status = "todo"
		if done {
			item.Status = "done"
		}
		item.UpdatedAt = time.Now().Unix()
		return nil
	})
	if err != nil {
		return memo.Item{}, err
	}
	a.memoReminders.Schedule(st, saved.ID, a.memoReminderCallback(st))
	return saved, nil
}

// ─── Reminders ───────────────────────────────────────────────────────────────

// ScheduleMemoReminders arms timers for every pending future reminder.
func (a *App) ScheduleMemoReminders() {
	st, err := a.ensureMemoStore()
	if err != nil {
		return
	}
	a.memoReminders.Sync(st, a.memoReminderCallback(st))
}

func (a *App) memoReminderCallback(st *memo.Store) func(memo.Item) {
	return func(item memo.Item) { a.fireMemoReminder(st, item) }
}

func (a *App) fireMemoReminder(st *memo.Store, alarm memo.Item) {
	item, err := st.UpdateMemo(alarm.ID, func(item *memo.Item) error {
		if item.Status == "done" || item.ReminderSentAt > 0 || item.ReminderAt != alarm.ReminderAt {
			return fmt.Errorf("obsolete reminder")
		}
		item.ReminderSentAt = time.Now().Unix()
		item.UpdatedAt = item.ReminderSentAt
		return nil
	})
	if err != nil {
		return
	}
	mode := item.ReminderMode
	if mode == "sound" || mode == "both" || mode == "" {
		macos.Beep()
	}
	if mode == "banner" || mode == "both" || mode == "" {
		macos.Notify("Hatch 备忘录", item.Title)
	}
	a.emit("memo:reminder", item)
}

// ─── Attachments & storage policy ────────────────────────────────────────────

// GetMemoSettings returns the effective attachment storage policy. Auto
// cleanup defaults to on until the user saves settings explicitly.
func (a *App) GetMemoSettings() memo.Settings {
	a.waitReady()
	a.mu.RLock()
	retain := memo.DefaultFileRetainDays
	auto := true
	if a.cfg != nil {
		if a.cfg.Memo.RetainDays > 0 {
			retain = a.cfg.Memo.RetainDays
		}
		if a.cfg.Memo.RetainDays > 0 || strings.TrimSpace(a.cfg.Memo.FilesDir) != "" {
			auto = a.cfg.Memo.AutoCleanup
		}
	}
	a.mu.RUnlock()
	return memo.Settings{FilesDir: a.memoFilesDir(), RetainDays: retain, AutoCleanup: auto}
}

func (a *App) SaveMemoSettings(filesDir string, retainDays int, autoCleanup bool) error {
	if err := a.waitReady(); err != nil {
		return err
	}
	if retainDays <= 0 {
		retainDays = memo.DefaultFileRetainDays
	}
	filesDir = strings.TrimSpace(filesDir)
	if filesDir == "" {
		filesDir = a.memoFilesDir()
	}
	filesDir = resolvedMemoFilesDir(filesDir)
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return err
	}
	err := a.updateConfig(func(cfg *config.Config) error {
		cfg.Memo = config.MemoSettings{FilesDir: filesDir, RetainDays: retainDays, AutoCleanup: autoCleanup}
		return nil
	})
	if err != nil {
		return err
	}
	if autoCleanup {
		_, err = a.CleanupMemoFiles()
		return err
	}
	return nil
}

// ImportMemoAttachment copies a local file into the managed directory (or
// wraps a URL as a link) and returns the attachment for the memo form.
func (a *App) ImportMemoAttachment(sourcePath, label, kind string) (memo.Attachment, error) {
	if err := a.waitReady(); err != nil {
		return memo.Attachment{}, err
	}
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	return memo.ImportAttachment(sourcePath, label, kind, a.memoFilesDir())
}

func (a *App) ImportAndAttachMemoFile(memoID, srcPath, title, kind string) (memo.Item, error) {
	st, err := a.ensureMemoStore()
	if err != nil {
		return memo.Item{}, err
	}
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	return st.ImportAndAttachMemoFile(memoID, srcPath, title, kind, a.memoFilesDir())
}

func (a *App) DeleteMemoAttachment(memoID, attachmentID string) (memo.Item, error) {
	st, err := a.ensureMemoStore()
	if err != nil {
		return memo.Item{}, err
	}
	return st.DeleteAttachment(memoID, attachmentID, a.memoFilesDir())
}

func (a *App) OpenMemoAttachment(att memo.Attachment) error {
	target, err := memo.OpenTarget(att)
	if err != nil {
		return err
	}
	return macos.Open(target)
}

func (a *App) GetMemoAttachmentPreview(att memo.Attachment) (memo.AttachmentPreview, error) {
	return memo.Preview(att, a.memoFilesDir())
}

// CleanupMemoFiles force-deletes expired managed attachment files.
func (a *App) CleanupMemoFiles() (int, error) {
	return a.cleanupMemoFiles(true)
}

func (a *App) applyMemoRetention() {
	if a.GetMemoSettings().AutoCleanup {
		_, _ = a.cleanupMemoFiles(false)
	}
}

func (a *App) cleanupMemoFiles(force bool) (int, error) {
	settings := a.GetMemoSettings()
	if !force && !settings.AutoCleanup {
		return 0, nil
	}
	st, err := a.ensureMemoStore()
	if err != nil {
		return 0, err
	}
	return st.CleanupAttachmentsChecked(settings.FilesDir, settings.RetainDays)
}

func (a *App) GetMemoAttachmentThumbnail(att memo.Attachment, maxDim int) (string, error) {
	return memo.ThumbnailPreview(att, a.memoFilesDir(), maxDim)
}
