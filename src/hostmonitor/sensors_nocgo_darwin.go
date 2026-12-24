//go:build !cgo

package hostmonitor

func sampleTemperature() *float64 { return nil }
func sampleFans() []int           { return nil }
