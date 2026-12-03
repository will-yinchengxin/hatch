//go:build !cgo

package hostmonitor

func readCPU() *cpuLoad { return nil }
