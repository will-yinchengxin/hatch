package scanner

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"hatch/core/config"
	"hatch/core/fsutil"
)

type DirDiagnosis struct {
	Dir               string          `json:"dir"`
	Exists            bool            `json:"exists"`
	ScriptCount       int             `json:"scriptCount"`
	NonExecFiles      []string        `json:"nonExecFiles"`
	NonExecCandidates []ExecCandidate `json:"nonExecCandidates"`
	SubdirCount       int             `json:"subdirCount"`
	SubdirSample      []string        `json:"subdirSample"`
	TotalFiles        int             `json:"totalFiles"`
}

// ConfiguredDir requires an exact match because ScanDir never recurses.
func ConfiguredDir(path string, dirs []config.Directory) (string, error) {
	dir := filepath.Clean(fsutil.ExpandHome(path))
	for _, d := range dirs {
		if d.IsScriptDir && filepath.Clean(fsutil.ExpandHome(d.Path)) == dir {
			return dir, nil
		}
	}
	return "", fmt.Errorf("未配置此脚本目录: %s", path)
}

// Decimal strings keep the full identity through JavaScript's JSON round trip.
type ExecCandidate struct {
	Path            string `json:"path"`
	Dev             uint64 `json:"dev,string" ts_type:"string"`
	Ino             uint64 `json:"ino,string" ts_type:"string"`
	Size            int64  `json:"size,string" ts_type:"string"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano,string" ts_type:"string"`
}

func identity(path string, st unix.Stat_t) ExecCandidate {
	return ExecCandidate{path, uint64(st.Dev), st.Ino, st.Size, st.Mtim.Nano()}
}

const dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// Only macOS's fixed system aliases are accepted. Never resolve a user
// symlink and then reopen the result by pathname.
func pinDir(path string) (*os.File, error) {
	if !filepath.IsAbs(path) || path == "/" || filepath.Clean(path) != path {
		return nil, fmt.Errorf("无效的目录: %q", path)
	}
	parts := strings.Split(path[1:], "/")
	root := "/"
	if runtime.GOOS == "darwin" && (parts[0] == "var" || parts[0] == "tmp") {
		root = "/private"
	}
	fd, err := unix.Open(root, dirFlags, 0)
	if err != nil {
		return nil, err
	}
	for _, part := range parts {
		next, err := unix.Openat(fd, part, dirFlags, 0)
		unix.Close(fd)
		if err != nil {
			return nil, &os.PathError{Op: "openat", Path: path, Err: err}
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), path), nil
}

func openEntry(dir *os.File, name string) (*os.File, unix.Stat_t, error) {
	var st unix.Stat_t
	// O_NONBLOCK prevents a swapped-in FIFO from blocking diagnosis.
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, st, err
	}
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, st, err
	}
	return os.NewFile(uintptr(fd), filepath.Join(dir.Name(), name)), st, nil
}

func scriptCandidate(f *os.File, st unix.Stat_t) bool {
	name := filepath.Base(f.Name())
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 ||
		strings.HasPrefix(name, ".") || ignoredExts[strings.ToLower(filepath.Ext(name))] {
		return false
	}
	header, err := io.ReadAll(io.LimitReader(f, 4096))
	return err == nil && bytes.IndexByte(header, 0) < 0 && (scriptExtension(name) || bytes.HasPrefix(header, []byte("#!")))
}

func DiagnoseDir(dirPath string) (DirDiagnosis, error) {
	path := filepath.Clean(fsutil.ExpandHome(dirPath))
	out := DirDiagnosis{Dir: path, NonExecFiles: []string{}, NonExecCandidates: []ExecCandidate{}, SubdirSample: []string{}}
	dir, err := pinDir(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return out, err
	}
	out.Exists = true
	slices.Sort(names)
	for _, name := range names {
		if strings.HasPrefix(name, ".") {
			continue
		}
		f, st, err := openEntry(dir, name)
		if err != nil {
			continue
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			out.SubdirCount++
			if len(out.SubdirSample) < 5 {
				out.SubdirSample = append(out.SubdirSample, name)
			}
		case unix.S_IFREG:
			out.TotalFiles++
			if !ignoredExts[strings.ToLower(filepath.Ext(name))] {
				candidate := st.Mode&0100 == 0 && scriptCandidate(f, st)
				if candidate || st.Mode&0111 != 0 {
					out.ScriptCount++
				}
				if candidate {
					out.NonExecFiles = append(out.NonExecFiles, f.Name())
					out.NonExecCandidates = append(out.NonExecCandidates, identity(f.Name(), st))
				}
			}
		}
		f.Close()
	}
	return out, nil
}

func MakeExecutable(dirs []config.Directory, candidates []ExecCandidate) (int, error) {
	// Retain the actual checked files through the entire batch. Reopening
	// by name after validation would allow a replacement to inherit approval.
	type checked struct {
		file      *os.File
		candidate ExecCandidate
	}
	var files []checked
	parents := make(map[string]*os.File)
	defer func() {
		for _, dir := range parents {
			dir.Close()
		}
		for _, item := range files {
			item.file.Close()
		}
	}()
	seen := make(map[ExecCandidate]bool)
	for _, c := range candidates {
		if seen[c] {
			continue
		}
		seen[c] = true
		if !filepath.IsAbs(c.Path) || filepath.Clean(c.Path) != c.Path {
			return 0, fmt.Errorf("无效的脚本路径: %s", c.Path)
		}
		parent, err := ConfiguredDir(filepath.Dir(c.Path), dirs)
		if err != nil {
			return 0, err
		}
		dir := parents[parent]
		if dir == nil {
			dir, err = pinDir(parent)
			if err != nil {
				return 0, err
			}
			parents[parent] = dir
		}
		f, st, err := openEntry(dir, filepath.Base(c.Path))
		if err != nil {
			return 0, err
		}
		files = append(files, checked{f, c})
		if identity(f.Name(), st) != c || !scriptCandidate(f, st) {
			return 0, fmt.Errorf("脚本已更改或不符合授权条件，请重新检查: %s", c.Path)
		}
	}
	changed := 0
	for _, item := range files {
		fd := int(item.file.Fd())
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return changed, err
		}
		if st.Nlink != 1 || identity(item.file.Name(), st) != item.candidate {
			return changed, fmt.Errorf("脚本已更改，请重新检查: %s", item.file.Name())
		}
		if err := checkEntry(parents[filepath.Dir(item.candidate.Path)], filepath.Base(item.candidate.Path), st); err != nil {
			return changed, err
		}
		if st.Mode&0100 != 0 {
			continue
		}
		if err := unix.Fchmod(fd, uint32(st.Mode)&07777|0100); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

const sampleScript = `#!/bin/zsh
# @hatch.name: 你好，Hatch
# @hatch.desc: 输入名字或选择预设，运行后在日志里查看问候。
# @hatch.arg: 名字 | | Hatch
# @hatch.preset: 向世界问好 | 世界

printf '你好，%s！\n' "${1:-Hatch}"
`

func checkEntry(dir *os.File, name string, expected unix.Stat_t) error {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if st.Dev != expected.Dev || st.Ino != expected.Ino {
		return fmt.Errorf("目录项已被替换: %s", name)
	}
	return nil
}

func removeEntry(dir *os.File, name string, expected unix.Stat_t, flags int) error {
	if err := checkEntry(dir, name, expected); err != nil {
		return err
	}
	return unix.Unlinkat(int(dir.Fd()), name, flags)
}

func writeSample(f *os.File) error {
	if _, err := f.WriteString(sampleScript); err != nil {
		return err
	}
	return unix.Fchmod(int(f.Fd()), 0755)
}

// Keep the directory pinned until registration commits or is compensated.
func createSampleAt(dir *os.File, write func(*os.File) error, register func(string) error) (string, error) {
	for i := 1; ; i++ {
		name := "hello-hatch.sh"
		if i > 1 {
			name = fmt.Sprintf("hello-hatch-%d.sh", i)
		}
		fd, err := unix.Openat(int(dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			return "", err
		}
		path := filepath.Join(dir.Name(), name)
		f := os.NewFile(uintptr(fd), path)
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			f.Close()
			return "", err // No proven identity for cleanup.
		}
		err = errors.Join(write(f), f.Close())
		if err == nil {
			err = checkEntry(dir, name, st)
		}
		if err == nil && register != nil {
			err = register(path)
		}
		if err != nil {
			return "", errors.Join(err, removeEntry(dir, name, st, 0))
		}
		return path, nil
	}
}

func CreateSample(path string) (string, error) {
	dir, err := pinDir(path)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	return createSampleAt(dir, writeSample, nil)
}

// Check exact paths before mkdirat, then aliases against the opened directory.
// An export-only entry takes precedence even if a script alias appears first.
func sampleDirAccess(dirs []config.Directory, path string, pinned *unix.Stat_t) (configured, authorized bool) {
	for _, d := range dirs {
		configuredPath := filepath.Clean(fsutil.ExpandHome(d.Path))
		if configuredPath != path {
			var st unix.Stat_t
			if pinned == nil || unix.Stat(configuredPath, &st) != nil || st.Dev != pinned.Dev || st.Ino != pinned.Ino {
				continue
			}
		}
		if !d.IsScriptDir {
			return true, false
		}
		configured = true
	}
	return configured, configured
}

// EnsureSampleDir selects and pins a directory under HOME. Only an already
// authorized script directory may contain anything besides our sample.
func EnsureSampleDir(dirs []config.Directory, register func(string) error) (string, error) {
	homePath, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	home, err := pinDir(homePath)
	if err != nil {
		return "", err
	}
	defer home.Close()
	for i := 0; ; i++ {
		name := "HatchScripts"
		if i == 1 {
			name += "-Demo"
		}
		if i > 1 {
			name += fmt.Sprintf("-Demo-%d", i)
		}
		path := filepath.Join(homePath, name)
		configured, authorized := sampleDirAccess(dirs, path, nil)
		if configured && (i != 0 || !authorized) {
			continue
		}
		err := unix.Mkdirat(int(home.Fd()), name, 0755)
		created := err == nil
		if !created {
			if !errors.Is(err, unix.EEXIST) {
				return "", err
			}
			if i != 0 {
				continue
			}
		}
		fd, err := unix.Openat(int(home.Fd()), name, dirFlags, 0)
		if err != nil {
			return "", err
		}
		dir := os.NewFile(uintptr(fd), path)
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			dir.Close()
			return "", err
		}
		configured, authorized = sampleDirAccess(dirs, path, &st)
		if configured && (i != 0 || !authorized) {
			dir.Close()
			if created {
				if err := removeEntry(home, name, st, unix.AT_REMOVEDIR); err != nil {
					return "", err
				}
			}
			continue
		}
		if !authorized && !created {
			_, err := dir.Readdirnames(1)
			if err != io.EOF {
				dir.Close()
				if err != nil {
					return "", err
				}
				continue
			}
		}
		defer dir.Close()
		var commit func(string) error
		if !authorized {
			commit = func(sample string) error {
				// Recheck the path to be persisted and reject any additional
				// entries, including hidden files added during creation.
				current, err := pinDir(path)
				if err != nil {
					return err
				}
				defer current.Close()
				if err := checkEntry(current, ".", st); err != nil {
					return err
				}
				names, err := current.Readdirnames(2)
				if err != nil {
					return err
				}
				if len(names) != 1 || names[0] != filepath.Base(sample) {
					return fmt.Errorf("示例目录内容已变更: %s", path)
				}
				return register(path)
			}
		}
		sample, err := createSampleAt(dir, writeSample, commit)
		if err != nil && created {
			err = errors.Join(err, removeEntry(home, name, st, unix.AT_REMOVEDIR))
		}
		return sample, err
	}
}
