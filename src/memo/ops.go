package memo

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"hatch/core/fsutil"
)

// DefaultFileRetainDays is used when config.Memo.RetainDays is 0.
const DefaultFileRetainDays = 90

// Dashboard is the memo hero stats.
type Dashboard struct {
	Today      int `json:"today"`
	Overdue    int `json:"overdue"`
	Reminders  int `json:"reminders"`
	ReviewDue  int `json:"reviewDue"`
	TotalMemos int `json:"totalMemos"`
	TotalVocab int `json:"totalVocab"`
}

// Settings is the effective attachment storage policy shown on the 存储 page.
type Settings struct {
	FilesDir    string `json:"filesDir"`
	RetainDays  int    `json:"retainDays"`
	AutoCleanup bool   `json:"autoCleanup"`
}

// AttachmentPreview carries an inline data URL for managed images.
type AttachmentPreview struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	DataURL string `json:"dataUrl,omitempty"`
	Path    string `json:"path,omitempty"`
}

// DefaultStorePath is ~/Library/Application Support/Hatch/memos.json.
func DefaultStorePath() string {
	return fsutil.AppDataPath("memos.json")
}

// DefaultFilesDir is ~/Library/Application Support/Hatch/memo-files.
func DefaultFilesDir() string {
	return fsutil.AppDataPath("memo-files")
}

// BuildDashboard counts today's/overdue/upcoming memos and due vocab reviews.
func (s *Store) BuildDashboard(now time.Time) Dashboard {
	today := now.Format("2006-01-02")
	var out Dashboard
	for _, item := range s.AllMemos() {
		out.TotalMemos++
		if item.Date == today && item.Status != "done" {
			out.Today++
		}
		if item.Status != "done" && item.ReminderAt > 0 {
			if item.ReminderAt < now.Unix() {
				out.Overdue++
			} else {
				out.Reminders++
			}
		}
	}
	for _, entry := range s.AllVocab() {
		out.TotalVocab++
		if entry.NextReviewAt == 0 || entry.NextReviewAt <= now.Unix() {
			out.ReviewDue++
		}
	}
	return out
}

// SortedMemos returns memos by date desc, then most recently updated.
func (s *Store) SortedMemos() []Item {
	items := s.AllMemos()
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Date != items[j].Date {
			return items[i].Date > items[j].Date
		}
		return items[i].UpdatedAt > items[j].UpdatedAt
	})
	return items
}

// SortedVocab returns vocab entries alphabetically (case-insensitive).
func (s *Store) SortedVocab() []VocabEntry {
	entries := s.AllVocab()
	sort.SliceStable(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Word) < strings.ToLower(entries[j].Word)
	})
	return entries
}

// PrepareItem fills ids, timestamps and defaults before a memo is saved, and
// re-arms the reminder when it was moved into the future.
func PrepareItem(item Item, now time.Time) Item {
	ts := now.Unix()
	if strings.TrimSpace(item.ID) == "" {
		item.ID = fmt.Sprintf("memo-%d", now.UnixNano())
		item.CreatedAt = ts
	}
	if item.CreatedAt == 0 {
		item.CreatedAt = ts
	}
	item.UpdatedAt = ts
	item.Title = strings.TrimSpace(item.Title)
	if item.Title == "" {
		item.Title = "未命名待办"
	}
	if item.Date == "" {
		item.Date = now.Format("2006-01-02")
	}
	if item.Status == "" {
		item.Status = "todo"
	}
	if item.ReminderMode == "" {
		item.ReminderMode = "both"
	}
	if item.ReminderAt > ts {
		item.ReminderSentAt = 0
	}
	return item
}

// PrepareVocab fills ids/timestamps and requires a word.
func PrepareVocab(entry VocabEntry, now time.Time) (VocabEntry, error) {
	ts := now.Unix()
	if strings.TrimSpace(entry.ID) == "" {
		entry.ID = fmt.Sprintf("word-%d", now.UnixNano())
		entry.CreatedAt = ts
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = ts
	}
	entry.Word = strings.TrimSpace(entry.Word)
	if entry.Word == "" {
		return VocabEntry{}, fmt.Errorf("英文单词不能为空")
	}
	entry.UpdatedAt = ts
	if entry.NextReviewAt == 0 {
		entry.NextReviewAt = ts
	}
	return entry, nil
}

// ApplyReview schedules the next review: hard → 1d and reset level, known →
// 3+2·level days, mastered → 14+3·level days (level +2).
func ApplyReview(entry VocabEntry, result string, now time.Time) VocabEntry {
	switch result {
	case "hard":
		entry.ReviewLevel = 0
		entry.NextReviewAt = now.AddDate(0, 0, 1).Unix()
	case "known":
		entry.ReviewLevel++
		entry.NextReviewAt = now.AddDate(0, 0, 3+entry.ReviewLevel*2).Unix()
	case "mastered":
		entry.ReviewLevel += 2
		entry.NextReviewAt = now.AddDate(0, 0, 14+entry.ReviewLevel*3).Unix()
	default:
		entry.NextReviewAt = now.AddDate(0, 0, 1).Unix()
	}
	entry.LastReviewedAt = now.Unix()
	entry.UpdatedAt = now.Unix()
	return entry
}

// ImportAttachment turns a URL into a link attachment, or copies a local file
// into <filesDir>/<YYYY-MM>/ and returns the managed attachment.
func ImportAttachment(sourcePath, label, kind, filesDir string) (Attachment, error) {
	sourcePath = strings.TrimSpace(sourcePath)
	label = strings.TrimSpace(label)
	kind = strings.TrimSpace(kind)
	if strings.HasPrefix(sourcePath, "http://") || strings.HasPrefix(sourcePath, "https://") {
		if label == "" {
			label = sourcePath
		}
		return Attachment{
			ID:        fmt.Sprintf("att-%d", time.Now().UnixNano()),
			Kind:      "link",
			Label:     label,
			URL:       sourcePath,
			CreatedAt: time.Now().Unix(),
		}, nil
	}
	sourcePath = fsutil.ExpandHome(sourcePath)
	info, err := os.Stat(sourcePath)
	if err != nil {
		return Attachment{}, err
	}
	if !info.Mode().IsRegular() {
		return Attachment{}, fmt.Errorf("附件必须是文件或 URL")
	}
	monthDir := filepath.Join(filesDir, time.Now().Format("2006-01"))
	if err := fsutil.CheckDirPath(monthDir); err != nil {
		return Attachment{}, err
	}
	if err := os.MkdirAll(monthDir, 0o755); err != nil {
		return Attachment{}, err
	}
	id := fmt.Sprintf("att-%d", time.Now().UnixNano())
	target := filepath.Join(monthDir, id+filepath.Ext(sourcePath))
	mimeType, err := fsutil.CopyFileWithMime(sourcePath, target)
	if err != nil {
		return Attachment{}, err
	}
	if label == "" {
		label = filepath.Base(sourcePath)
	}
	if kind == "" || kind == "file" {
		if strings.HasPrefix(mimeType, "image/") {
			kind = "image"
		} else {
			kind = "file"
		}
	}
	return Attachment{
		ID:          id,
		Kind:        kind,
		Label:       label,
		SourcePath:  sourcePath,
		ManagedPath: target,
		Mime:        mimeType,
		Size:        info.Size(),
		CreatedAt:   time.Now().Unix(),
	}, nil
}

// Copy outside the store lock. Recheck the ID at commit so a concurrent
// delete wins and unrelated edits made during the copy are preserved.
func (s *Store) ImportAndAttachMemoFile(id, src, title, kind, root string) (Item, error) {
	s.mu.RLock()
	_, ok := s.memoIndex[id]
	blocked := s.readOnly
	s.mu.RUnlock()
	if blocked != nil {
		return Item{}, blocked
	}
	if !ok {
		return Item{}, fmt.Errorf("memo not found: %s", id)
	}
	att, err := ImportAttachment(src, title, kind, root)
	if err != nil {
		return Item{}, err
	}
	return s.attachImported(id, att, root)
}

func (s *Store) attachImported(id string, att Attachment, root string) (Item, error) {
	item, err := s.UpdateMemo(id, func(item *Item) error {
		item.Attachments = append(item.Attachments, att)
		item.UpdatedAt = time.Now().Unix()
		return nil
	})
	if err != nil && managedCopy(att, root) {
		root = filepath.Clean(root)
		cleanup := checkManaged(att.ManagedPath, root)
		if cleanup == nil {
			cleanup = os.Remove(att.ManagedPath)
		}
		if !os.IsNotExist(cleanup) {
			err = errors.Join(err, cleanup)
		}
	}
	return item, err
}

// OpenTarget returns where an attachment should be opened from.
func OpenTarget(att Attachment) (string, error) {
	switch {
	case att.URL != "":
		return att.URL, nil
	case att.ManagedPath != "":
		return att.ManagedPath, nil
	case att.SourcePath != "":
		return att.SourcePath, nil
	default:
		return "", fmt.Errorf("附件没有可打开的位置")
	}
}

// Preview inlines managed images as a data URL; other kinds return metadata only.
func Preview(att Attachment, filesDir string) (AttachmentPreview, error) {
	out := AttachmentPreview{ID: att.ID, Kind: att.Kind, Label: att.Label, Path: att.ManagedPath}
	if att.Kind != "image" || att.ManagedPath == "" || !fsutil.IsPathInside(att.ManagedPath, filesDir) {
		return out, nil
	}
	data, err := os.ReadFile(att.ManagedPath)
	if err != nil {
		return out, err
	}
	mimeType := att.Mime
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	out.DataURL = "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
	return out, nil
}

// CleanupAttachments deletes managed attachment files older than retainDays
// and marks them CleanedAt; memo text records are kept. Returns files removed.
func (s *Store) CleanupAttachments(filesDir string, retainDays int) int {
	count, err := s.CleanupAttachmentsChecked(filesDir, retainDays)
	if err != nil {
		slog.Warn("attachment cleanup", "error", err)
	}
	return count
}

func (s *Store) CleanupAttachmentsChecked(filesDir string, retainDays int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.readOnly != nil {
		return 0, s.readOnly
	}
	cutoff := time.Now().AddDate(0, 0, -retainDays).Unix()
	now := time.Now().Unix()
	next := s.data
	next.Memos = slices.Clone(next.Memos)
	var removed []Attachment
	var failures error
	for i, v := range next.Memos {
		item := cloneItem(v)
		for j, att := range item.Attachments {
			if att.CleanedAt > 0 || att.CreatedAt > cutoff || !managedCopy(att, filesDir) {
				continue
			}
			if err := checkManaged(att.ManagedPath, filesDir); err != nil && !os.IsNotExist(err) {
				failures = errors.Join(failures, err)
				continue
			}
			removed = append(removed, att)
			item.Attachments[j].CleanedAt = now
			item.UpdatedAt = now
			next.Memos[i] = item
		}
	}
	if len(removed) == 0 {
		return 0, failures
	}
	n, err := s.commitFilesLocked(next, filesDir, removed)
	return n, errors.Join(err, failures)
}

func (s *Store) DeleteAttachment(id, attachmentID, root string) (Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i, ok := s.memoIndex[id]; ok {
		item := cloneItem(s.data.Memos[i])
		var removed []Attachment
		item.Attachments = slices.DeleteFunc(item.Attachments, func(att Attachment) bool {
			if att.ID != attachmentID {
				return false
			}
			removed = append(removed, att)
			return true
		})
		item.UpdatedAt = time.Now().Unix()
		next := s.data
		next.Memos = slices.Clone(next.Memos)
		next.Memos[i] = cloneItem(item)
		_, err := s.commitFilesLocked(next, root, removed)
		return item, err
	}
	return Item{}, fmt.Errorf("memo not found: %s", id)
}

func managedCopy(att Attachment, root string) bool {
	return root != "" && att.ManagedPath != "" && att.CleanedAt == 0 && fsutil.IsPathInside(att.ManagedPath, root)
}

// Quarantine on the same volume under the store lock shared with Restore.
// Never unlink the original name after committing metadata.
func (s *Store) commitFilesLocked(next Data, root string, removed []Attachment) (int, error) {
	if s.readOnly != nil {
		return 0, s.readOnly
	}
	keep := map[string]bool{}
	for _, item := range next.Memos {
		for _, att := range item.Attachments {
			if managedCopy(att, root) {
				keep[filepath.Clean(att.ManagedPath)] = true
			}
		}
	}
	var dir string
	type move struct{ src, dst string }
	var moved []move
	rollback := func(cause error) (int, error) {
		var restoreErr error
		for _, m := range moved {
			restoreErr = errors.Join(restoreErr, os.Rename(m.dst, m.src))
		}
		if dir != "" && restoreErr == nil {
			restoreErr = os.Remove(dir)
		}
		return 0, errors.Join(cause, restoreErr)
	}
	for _, att := range removed {
		path := filepath.Clean(att.ManagedPath)
		if !managedCopy(att, root) || keep[path] {
			continue
		}
		if err := checkManaged(path, root); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return rollback(err)
		}
		if dir == "" {
			var err error
			dir, err = os.MkdirTemp(root, ".hatch-delete-*")
			if err != nil {
				return rollback(err)
			}
		}
		dst := filepath.Join(dir, fmt.Sprint(len(moved)))
		if err := os.Rename(path, dst); err != nil {
			return rollback(err)
		}
		moved = append(moved, move{path, dst})
	}
	if err := s.commitLocked(next); err != nil {
		return rollback(err)
	}
	if dir == "" {
		return 0, nil
	}
	return len(moved), os.RemoveAll(dir)
}

func checkManaged(path, root string) error {
	if err := fsutil.CheckDirPath(root); err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	target := filepath.Join(parent, filepath.Base(path))
	if !fsutil.IsPathInside(target, real) {
		return fmt.Errorf("attachment outside managed root")
	}
	info, err := os.Lstat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a managed regular file: %s", path)
	}
	return nil
}

var thumbnailSlots = make(chan struct{}, 2)

// ThumbnailPreview only decodes managed bitmaps. Limit both compressed and
// decoded size before allowing an allocation proportional to pixel count.
func ThumbnailPreview(att Attachment, filesDir string, maxDim int) (string, error) {
	if att.Kind != "image" || filesDir == "" || !fsutil.IsPathInside(att.ManagedPath, filesDir) {
		return "", os.ErrInvalid
	}
	thumbnailSlots <- struct{}{}
	defer func() { <-thumbnailSlots }()
	root, err := filepath.EvalSymlinks(filesDir)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(att.ManagedPath))
	if err != nil {
		return "", err
	}
	path := filepath.Join(parent, filepath.Base(att.ManagedPath))
	if !fsutil.IsPathInside(path, root) {
		return "", os.ErrInvalid
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	const maxBytes = 32 << 20
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxBytes {
		return "", fmt.Errorf("附件过大或类型不支持")
	}
	// Decode exactly the bytes checked by DecodeConfig, even if the file changes.
	data := make([]byte, fi.Size())
	_, err = io.ReadFull(f, data)
	if err != nil {
		return "", err
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if (format != "jpeg" && format != "png" && format != "gif") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 32768 || cfg.Height > 32768 || cfg.Width > 24_000_000/cfg.Height {
		return "", fmt.Errorf("图片尺寸或格式不支持")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	if maxDim <= 0 {
		maxDim = 320
	}
	maxDim = min(maxDim, 1024)
	thumb := scaleThumbnail(src, maxDim)
	var out bytes.Buffer
	mime := "image/jpeg"
	if thumb.Opaque() {
		err = jpeg.Encode(&out, thumb, &jpeg.Options{Quality: 85})
	} else {
		mime = "image/png"
		err = png.Encode(&out, thumb)
	}
	if err != nil {
		return "", err
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

// The integer grid gives each source pixel its exact overlap with the
// destination pixel, including non-integral ratios. Average premultiplied RGBA.
func scaleThumbnail(src image.Image, maxDim int) *image.RGBA {
	b := src.Bounds()
	dx, dy := b.Dx(), b.Dy()
	scale := max(maxDim, dx, dy)
	w, h := max(1, dx*maxDim/scale), max(1, dy*maxDim/scale)
	thumb := image.NewRGBA(image.Rect(0, 0, w, h))
	fast, _ := src.(image.RGBA64Image)
	divisor := uint64(dx * dy * 257)
	for y := 0; y < h; y++ {
		y0, y1 := y*dy, (y+1)*dy
		for x := 0; x < w; x++ {
			x0, x1 := x*dx, (x+1)*dx
			var r, g, blue, a uint64
			for sy := y0 / h; sy*h < y1; sy++ {
				wy := min((sy+1)*h, y1) - max(sy*h, y0)
				for sx := x0 / w; sx*w < x1; sx++ {
					wx := min((sx+1)*w, x1) - max(sx*w, x0)
					weight := uint64(wx * wy)
					var c color.RGBA64
					if fast != nil {
						c = fast.RGBA64At(b.Min.X+sx, b.Min.Y+sy)
					} else {
						c = color.RGBA64Model.Convert(src.At(b.Min.X+sx, b.Min.Y+sy)).(color.RGBA64)
					}
					r += uint64(c.R) * weight
					g += uint64(c.G) * weight
					blue += uint64(c.B) * weight
					a += uint64(c.A) * weight
				}
			}
			thumb.SetRGBA(x, y, color.RGBA{uint8(r / divisor), uint8(g / divisor), uint8(blue / divisor), uint8(a / divisor)})
		}
	}
	return thumb
}
