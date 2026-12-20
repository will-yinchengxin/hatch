//go:build !cgo

package hostmonitor

import "errors"

func acquireSleepAssertions(int, bool) (func(), error) {
	return nil, errors.New("防休眠需要启用 CGO 的 macOS 构建")
}
