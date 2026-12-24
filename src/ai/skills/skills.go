// Package skills manages the Hatch SKILL.md master store and its one-way sync
// into the global Claude, Codex and Antigravity skill directories.
package skills

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"hatch/ai/agent"
	"hatch/core/fsutil"
)

const (
	TargetClaude      = agent.TargetClaude
	TargetCodex       = agent.TargetCodex
	TargetAntigravity = agent.TargetAntigravity
)

var syncMu sync.Mutex

// Entry describes one skill in the Hatch master store.
type Entry struct {
	Name          string `json:"name"`
	Description   string `json:"description"`
	InClaude      bool   `json:"inClaude"`
	InCodex       bool   `json:"inCodex"`
	InAntigravity bool   `json:"inAntigravity"`
	HasAgents     bool   `json:"hasAgents"`
	HasRefs       bool   `json:"hasRefs"`
	ModTime       int64  `json:"modTime"` // unix seconds
}

// ImportResult reports what ImportFrom did.
type ImportResult struct {
	Imported  []string         `json:"imported"`
	Skipped   []string         `json:"skipped"`
	Conflicts []ImportConflict `json:"conflicts"`
}

// ImportConflict reports a same-name skill whose source and master content differ.
type ImportConflict struct {
	Name          string `json:"name"`
	Source        string `json:"source"`
	MasterModTime int64  `json:"masterModTime"`
	SourceModTime int64  `json:"sourceModTime"`
	MasterPath    string `json:"masterPath"`
	SourcePath    string `json:"sourcePath"`
}

// Stats are the quick counts for the hero stats.
type Stats struct {
	Total       int `json:"total"`
	Claude      int `json:"claude"`
	Codex       int `json:"codex"`
	Antigravity int `json:"antigravity"`
	Both        int `json:"both"`
}

// DefaultDir is ~/Library/Application Support/Hatch/skills (not created).
func DefaultDir() string {
	return fsutil.AppDataPath("skills")
}

// Store is the master store rooted at Dir.
type Store struct {
	Dir string
}

// Open returns the store at dir (or DefaultDir when empty) and ensures it exists.
func Open(dir string) (Store, error) {
	if dir == "" {
		d, err := fsutil.AppDataDir("skills")
		if err != nil {
			return Store{}, err
		}
		dir = d
	}
	if err := fsutil.CheckDirPath(dir); err != nil {
		return Store{}, err
	}
	return Store{Dir: dir}, os.MkdirAll(dir, 0o755)
}

// TargetDir returns (and creates) the global skill directory for target.
func TargetDir(target string) (string, error) {
	dir, err := targetPath(target)
	if err != nil {
		return "", err
	}
	if err := fsutil.CheckDirPath(dir); err != nil {
		return "", err
	}
	return dir, os.MkdirAll(dir, 0o755)
}

func targetPath(target string) (string, error) {
	switch target {
	case TargetClaude:
		return agent.ClaudeSkillsDir()
	case TargetCodex:
		return agent.CodexSkillsDir()
	case TargetAntigravity:
		return agent.AntigravitySkillsDir()
	default:
		return "", fmt.Errorf("unknown target: %s", target)
	}
}

// InvalidName rejects empty names and anything that could escape the store.
func InvalidName(name string) bool {
	return strings.HasPrefix(name, ".") || strings.EqualFold(name, "synced") || strings.Contains(name, "..") || strings.ContainsAny(name, "/\\") ||
		strings.TrimSpace(name) == "" || strings.IndexFunc(name, unicode.IsControl) >= 0
}

// Missing copies are harmless. Existing directories require a real marker.
func checkSkill(root, name string, creating bool) error {
	if err := checkName(name); err != nil {
		return err
	}
	if err := fsutil.CheckDirPath(root); err != nil {
		return err
	}
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("unsafe skill directory %s", path)
	}
	marker, err := os.Lstat(filepath.Join(path, "SKILL.md"))
	if creating && os.IsNotExist(err) {
		return nil
	}
	if err != nil || !marker.Mode().IsRegular() {
		return fmt.Errorf("missing or unsafe SKILL.md in %s", path)
	}
	return nil
}

func removeSkill(root, name string) error {
	if err := checkSkill(root, name, false); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(root, name))
}

func checkName(name string) error {
	if InvalidName(name) {
		return fmt.Errorf("invalid skill name")
	}
	return nil
}

// Snapshot shares the list and counts requested together by the skills page.
type Snapshot struct {
	mu    sync.Mutex
	dir   string
	until time.Time
	list  []Entry
}

func (s *Snapshot) Invalidate() {
	s.mu.Lock()
	s.until = time.Time{}
	s.list = nil
	s.mu.Unlock()
}

func (s *Snapshot) List(store Store) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dir == store.Dir && time.Now().Before(s.until) {
		return slices.Clone(s.list), nil
	}
	list, err := store.List()
	if err != nil {
		s.until = time.Time{}
		return nil, err
	}
	s.dir, s.list, s.until = store.Dir, slices.Clone(list), time.Now().Add(time.Second)
	return list, nil
}

// List returns every skill (a subdir with SKILL.md) newest first.
func (s Store) List() ([]Entry, error) {
	claudeDir, _ := targetPath(TargetClaude)
	codexDir, _ := targetPath(TargetCodex)
	antigravityDir, _ := targetPath(TargetAntigravity)

	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range entries {
		skillPath := filepath.Join(s.Dir, e.Name())
		if !isSkillDir(skillPath, e) {
			continue
		}
		modTime := int64(0)
		if fi, _ := e.Info(); fi != nil {
			modTime = fi.ModTime().Unix()
		}
		out = append(out, Entry{
			Name:          e.Name(),
			Description:   parseDescription(skillPath),
			InClaude:      claudeDir != "" && fsutil.DirExists(filepath.Join(claudeDir, e.Name())),
			InCodex:       codexDir != "" && fsutil.DirExists(filepath.Join(codexDir, e.Name())),
			InAntigravity: antigravityDir != "" && fsutil.DirExists(filepath.Join(antigravityDir, e.Name())),
			HasAgents:     fsutil.DirExists(filepath.Join(skillPath, "agents")),
			HasRefs:       fsutil.DirExists(filepath.Join(skillPath, "references")),
			ModTime:       modTime,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime > out[j].ModTime })
	return out, nil
}

// CountStats summarizes a skill list.
func CountStats(list []Entry) Stats {
	st := Stats{Total: len(list)}
	for _, s := range list {
		if s.InClaude {
			st.Claude++
		}
		if s.InCodex {
			st.Codex++
		}
		if s.InAntigravity {
			st.Antigravity++
		}
		if s.InClaude && s.InCodex {
			st.Both++
		}
	}
	return st
}

// Exists reports whether name is a directory in the master store.
func (s Store) Exists(name string) bool {
	return fsutil.DirExists(filepath.Join(s.Dir, name))
}

// Content returns SKILL.md for one skill.
func (s Store) Content(name string) (string, error) {
	if err := checkSkill(s.Dir, name, false); err != nil {
		return "", err
	}
	return readMarker(filepath.Join(s.Dir, name))
}

func readMarker(dir string) (string, error) {
	f, err := fsutil.OpenRegularNoFollow(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// Save creates or updates SKILL.md; existing sub-dirs are preserved.
func (s Store) Save(name, content string) error {
	syncMu.Lock()
	defer syncMu.Unlock()
	if err := checkSkill(s.Dir, name, true); err != nil {
		return err
	}
	skillDir := filepath.Join(s.Dir, name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return err
	}
	return fsutil.AtomicWriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644)
}

// Delete removes a skill from the master store only.
func (s Store) Delete(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	syncMu.Lock()
	defer syncMu.Unlock()
	return removeSkill(s.Dir, name)
}

// DeleteEverywhere removes a skill from the master store and all sync targets.
func (s Store) DeleteEverywhere(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	syncMu.Lock()
	defer syncMu.Unlock()
	roots := []string{s.Dir}
	for _, target := range []string{TargetClaude, TargetCodex, TargetAntigravity} {
		dir, err := targetPath(target)
		if err != nil {
			return err
		}
		roots = append(roots, dir)
	}
	for _, dir := range roots {
		if err := checkSkill(dir, name, false); err != nil {
			return err
		}
	}
	for _, dir := range roots {
		if err := removeSkill(dir, name); err != nil {
			return err
		}
	}
	return nil
}

// SetSync copies master/name → target/name (enabled) or removes target/name.
func (s Store) SetSync(name, target string, enabled bool) error {
	if err := checkName(name); err != nil {
		return err
	}
	syncMu.Lock()
	defer syncMu.Unlock()
	src := filepath.Join(s.Dir, name)
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("skill not found in master store: %s", name)
	}
	base, err := TargetDir(target)
	if err != nil {
		return err
	}
	dst := filepath.Join(base, name)
	dstInfo, err := os.Lstat(dst)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if dstInfo != nil && os.SameFile(srcInfo, dstInfo) {
		if enabled {
			return nil
		}
		return fmt.Errorf("同步目标就是 Hatch 主库，无法单独移除")
	}
	if !enabled {
		return removeSkill(base, name)
	}
	return replaceSkillCopy(src, dst, dstInfo != nil)
}

func replaceSkillCopy(src, dst string, exists bool) error {
	for _, path := range []string{src, dst} {
		if err := checkSkill(filepath.Dir(path), filepath.Base(path), false); err != nil {
			return err
		}
	}
	staging, err := os.MkdirTemp(filepath.Dir(dst), ".hatch-skill-")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(staging)
		}
	}()
	next := filepath.Join(staging, "next")
	if err := fsutil.CopyDir(src, next); err != nil {
		return err
	}
	previous := filepath.Join(staging, "previous")
	if exists {
		if err := os.Rename(dst, previous); err != nil {
			return err
		}
	}
	if err := os.Rename(next, dst); err != nil {
		if exists {
			if restoreErr := os.Rename(previous, dst); restoreErr != nil {
				cleanup = false
				return fmt.Errorf("同步失败: %w；副本位于 %s: %v", err, previous, restoreErr)
			}
		}
		return err
	}
	return nil
}

// ImportFrom copies new skill dirs from a client into the
// master store. Same-name skills are fingerprinted; matching content is
// skipped, while differing content is returned as a conflict for user choice.
func (s Store) ImportFrom(source string) (ImportResult, error) {
	syncMu.Lock()
	defer syncMu.Unlock()
	if err := fsutil.CheckDirPath(s.Dir); err != nil {
		return ImportResult{}, err
	}
	srcBase, err := TargetDir(source)
	if err != nil {
		return ImportResult{}, err
	}
	entries, err := os.ReadDir(srcBase)
	if err != nil {
		return ImportResult{}, err
	}

	var result ImportResult
	for _, e := range entries {
		src := filepath.Join(srcBase, e.Name())
		// Client bookkeeping dirs (.trash, .system, synced/) are not skills.
		if !isSkillDir(src, e) {
			continue
		}
		dst := filepath.Join(s.Dir, e.Name())
		if !fsutil.DirExists(dst) {
			if err := replaceSkillCopy(src, dst, false); err != nil {
				result.Skipped = append(result.Skipped, e.Name()+" (error: "+err.Error()+")")
				continue
			}
			result.Imported = append(result.Imported, e.Name())
			continue
		}
		srcHash, srcMod, err := Fingerprint(src)
		if err != nil {
			result.Skipped = append(result.Skipped, e.Name()+" (error: "+err.Error()+")")
			continue
		}
		dstHash, dstMod, err := Fingerprint(dst)
		if err != nil {
			result.Skipped = append(result.Skipped, e.Name()+" (error: "+err.Error()+")")
			continue
		}
		if srcHash == dstHash {
			result.Skipped = append(result.Skipped, e.Name())
			continue
		}
		result.Conflicts = append(result.Conflicts, ImportConflict{
			Name:          e.Name(),
			Source:        source,
			MasterModTime: dstMod,
			SourceModTime: srcMod,
			MasterPath:    dst,
			SourcePath:    src,
		})
	}
	return result, nil
}

// ResolveConflict replaces the master copy with source's when useSource is true.
func (s Store) ResolveConflict(name, source string, useSource bool) error {
	syncMu.Lock()
	defer syncMu.Unlock()
	if err := checkName(name); err != nil {
		return err
	}
	srcBase, err := TargetDir(source)
	if err != nil {
		return err
	}
	if !useSource {
		return nil
	}
	src := filepath.Join(srcBase, name)
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("skill not found in %s: %s", source, name)
	}
	dst := filepath.Join(s.Dir, name)
	return replaceSkillCopy(src, dst, fsutil.DirExists(dst))
}

// TargetMatchesMaster reports whether target's copy of name is absent or
// byte-identical to the master copy (i.e. safe for Hatch to overwrite/remove).
func (s Store) TargetMatchesMaster(name, target string) bool {
	base, err := TargetDir(target)
	if err != nil {
		return false
	}
	dst := filepath.Join(base, name)
	if !fsutil.DirExists(dst) {
		return true
	}
	left, _, err := Fingerprint(filepath.Join(s.Dir, name))
	if err != nil {
		return false
	}
	right, _, err := Fingerprint(dst)
	return err == nil && left == right
}

// Template returns a starter SKILL.md for a new skill.
func Template(name string) string {
	return fmt.Sprintf(`---
name: %s
description:
triggers:
  -
---

# %s

在此描述 Skill 的功能和使用场景。

## 使用方式

## 示例
`, name, name)
}

// Fingerprint hashes every file (relative path + content) under dir and
// returns the newest file mtime alongside.
func Fingerprint(dir string) (string, int64, error) {
	var files []string
	var latest int64
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		files = append(files, rel)
		if mt := info.ModTime().Unix(); mt > latest {
			latest = mt
		}
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, rel := range files {
		f, err := fsutil.OpenRegularNoFollow(filepath.Join(dir, rel))
		if err != nil {
			return "", 0, err
		}
		h.Write([]byte(rel))
		h.Write([]byte{0})
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return "", 0, err
		}
		h.Write([]byte{0})
	}
	if len(files) == 0 {
		if fi, err := os.Stat(dir); err == nil {
			latest = fi.ModTime().Unix()
		}
	}
	return hex.EncodeToString(h.Sum(nil)), latest, nil
}

// isSkillDir reports whether e is a visible directory holding a SKILL.md.
func isSkillDir(path string, e os.DirEntry) bool {
	if !e.IsDir() || InvalidName(e.Name()) {
		return false
	}
	marker, err := os.Lstat(filepath.Join(path, "SKILL.md"))
	return err == nil && marker.Mode().IsRegular()
}

// parseDescription reads the description field from SKILL.md YAML frontmatter.
func parseDescription(skillDir string) string {
	content, err := readMarker(skillDir)
	if err != nil {
		return ""
	}
	if !strings.HasPrefix(content, "---") {
		return ""
	}
	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Scan() // consume opening "---"
	for scanner.Scan() {
		line := scanner.Text()
		if line == "---" {
			break
		}
		if strings.HasPrefix(line, "description:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "description:"))
		}
	}
	return ""
}
