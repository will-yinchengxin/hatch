package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"hatch/core/fsutil"
	"hatch/core/macos"
)

// AntigravityConfig is an editable snapshot of the CLI's settings.json.
type AntigravityConfig struct {
	Content  string `json:"content"`
	Model    string `json:"model"`
	Revision string `json:"revision"`
	Valid    bool   `json:"valid"`
}

var antigravityConfigMu sync.Mutex

func antigravitySettingsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")
	resolved, err := filepath.EvalSymlinks(path)
	switch {
	case err == nil:
		return resolved, nil
	case !os.IsNotExist(err):
		return "", err
	}
	if _, err := os.Lstat(path); err == nil {
		return "", errors.New("Antigravity 配置文件指向不存在的路径")
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return path, nil
}

func ReadAntigravityConfig() (AntigravityConfig, error) {
	path, err := antigravitySettingsPath()
	if err != nil {
		return AntigravityConfig{}, err
	}
	return readAntigravityConfig(path)
}

func readAntigravityConfig(path string) (AntigravityConfig, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return AntigravityConfig{Content: "{}\n", Revision: "missing", Valid: true}, nil
	}
	if err != nil {
		return AntigravityConfig{}, err
	}
	return antigravityConfigSnapshot(string(data)), nil
}

func antigravityConfigSnapshot(content string) AntigravityConfig {
	cfg := AntigravityConfig{
		Content:  content,
		Revision: fmt.Sprintf("%x", sha256.Sum256([]byte(content))),
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(content), &fields) != nil || fields == nil {
		return cfg
	}
	if value, ok := fields["model"]; ok {
		if !bytes.HasPrefix(bytes.TrimSpace(value), []byte{'"'}) || json.Unmarshal(value, &cfg.Model) != nil {
			return cfg
		}
	}
	cfg.Valid = true
	return cfg
}

func SaveAntigravityConfig(content, revision string) (AntigravityConfig, error) {
	return updateAntigravityConfig(revision, func(AntigravityConfig) (string, error) {
		return content, nil
	})
}

func SetAntigravityModel(model, revision string) (AntigravityConfig, error) {
	return updateAntigravityConfig(revision, func(current AntigravityConfig) (string, error) {
		if !current.Valid {
			return "", errors.New("请先在 JSON 编辑器中修正 Antigravity 配置")
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(current.Content), &fields); err != nil {
			return "", err
		}
		if model = strings.TrimSpace(model); model == "" {
			delete(fields, "model")
		} else {
			// A JSON string marshal cannot fail. RawMessage preserves all other values.
			fields["model"], _ = json.Marshal(model)
		}
		out, err := json.MarshalIndent(fields, "", "  ")
		return string(out) + "\n", err
	})
}

func updateAntigravityConfig(revision string, edit func(AntigravityConfig) (string, error)) (AntigravityConfig, error) {
	antigravityConfigMu.Lock()
	defer antigravityConfigMu.Unlock()

	path, err := antigravitySettingsPath()
	if err != nil {
		return AntigravityConfig{}, err
	}
	current, err := readAntigravityConfig(path)
	if err != nil {
		return AntigravityConfig{}, err
	}
	if revision != current.Revision {
		return AntigravityConfig{}, errors.New("Antigravity 配置已被其他程序修改，请重新读取后再保存")
	}
	content, err := edit(current)
	if err != nil {
		return AntigravityConfig{}, err
	}
	next := antigravityConfigSnapshot(content)
	if !next.Valid {
		return AntigravityConfig{}, errors.New("配置必须为有效的 JSON 对象，model 若存在必须是字符串")
	}
	if current.Content == content && current.Revision != "missing" {
		return current, nil
	}
	if err := writeAntigravityConfig(path, content); err != nil {
		return AntigravityConfig{}, err
	}
	return next, nil
}

func writeAntigravityConfig(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".hatch-agy-settings-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.WriteString(content)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return err
	}
	if err := fsutil.BackupIfExists(path); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ListAntigravityModels reads the locally authenticated CLI's account model list.
func ListAntigravityModels(ctx context.Context) ([]string, error) {
	path := macos.FindCLI("agy")
	if path == "" {
		return nil, errors.New("请先安装 Antigravity CLI")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "models")
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), "Please sign in") {
		return nil, errors.New("请先在终端运行 agy 登录，再读取账号模型")
	}
	if err != nil || ctx.Err() != nil {
		return nil, errors.New("读取 Antigravity 账号模型失败，请检查网络或在终端运行 agy models")
	}
	models := parseAntigravityModelLabels(string(out))
	if len(models) == 0 {
		return nil, errors.New("agy models 未返回可用模型，可手动填写 /model 中的名称")
	}
	return models, nil
}

var antigravityModelRow = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*(?:\t| {2,})\s*(\S.*)$`)

func parseAntigravityModelLabels(out string) []string {
	var models []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		match := antigravityModelRow.FindStringSubmatch(strings.TrimSpace(line))
		if len(match) == 2 && !seen[match[1]] {
			models = append(models, match[1])
			seen[match[1]] = true
		}
	}
	return models
}
