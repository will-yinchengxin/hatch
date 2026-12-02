package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"

	"hatch/core/macos"
)

// AntigravityUsageGroup holds the separate quota windows for one model group.
type AntigravityUsageGroup struct {
	Name    string                   `json:"name"`
	Windows []AntigravityUsageWindow `json:"windows"`
}

type AntigravityUsageWindow struct {
	Label       string  `json:"label"`
	Available   bool    `json:"available"`
	UsedPercent float64 `json:"usedPercent"`
	LeftPercent float64 `json:"leftPercent"`
	ResetIn     string  `json:"resetIn"`
	ResetAt     string  `json:"resetAt"`
}

// FetchAntigravityUsage reads quota using agy's installed account session.
func FetchAntigravityUsage(ctx context.Context) ([]AntigravityUsageGroup, error) {
	path := macos.FindCLI("agy")
	if path == "" {
		return nil, errors.New("请先安装 Antigravity CLI")
	}

	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "usage", "--json")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, errors.New("读取 Antigravity 用量超时，请点击 ↻ 重试")
	}
	if err == nil {
		if groups, parseErr := parseAntigravityUsage(out); parseErr == nil {
			return groups, nil
		}
	}

	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		out = append(out, exitErr.Stderr...)
	}
	if strings.Contains(strings.ToLower(string(out)), "sign in") {
		return nil, errors.New("请先在终端运行 agy 登录，再刷新用量")
	}
	return nil, errors.New("无法读取 Antigravity 用量，请检查网络和 CLI 版本")
}

func parseAntigravityUsage(output []byte) ([]AntigravityUsageGroup, error) {
	var response struct {
		Status  string `json:"status"`
		Command struct {
			Name string `json:"name"`
			Data *struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						Window            string   `json:"window"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(output, &response); err != nil {
		return nil, err
	}
	if response.Status != "SUCCESS" || response.Command.Name != "usage" || response.Command.Data == nil {
		return nil, errors.New("agy 未返回有效的用量数据")
	}

	groups := make([]AntigravityUsageGroup, 0, len(response.Command.Data.Groups))
	for _, group := range response.Command.Data.Groups {
		windows := []AntigravityUsageWindow{{Label: "5h"}, {Label: "7d"}}
		for _, bucket := range group.Buckets {
			if bucket.RemainingFraction == nil || *bucket.RemainingFraction < 0 || *bucket.RemainingFraction > 1 {
				continue
			}
			var window *AntigravityUsageWindow
			switch bucket.Window {
			case "5h":
				window = &windows[0]
			case "weekly":
				window = &windows[1]
			default:
				continue
			}
			window.Available = true
			window.LeftPercent = *bucket.RemainingFraction * 100
			window.UsedPercent = 100 - window.LeftPercent
			// agy uses the Unix epoch when there is no scheduled reset.
			if reset, err := time.Parse(time.RFC3339, bucket.ResetTime); err == nil && reset.Unix() > 0 {
				window.ResetAt = formatBeijingTime(reset.Unix())
				window.ResetIn = formatResetCountdown(reset.Unix())
			}
		}
		groups = append(groups, AntigravityUsageGroup{Name: group.Name, Windows: windows})
	}
	return groups, nil
}
