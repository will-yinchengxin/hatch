//go:build cgo

package hostmonitor

import smc "github.com/caseymrm/go-smc"

func sampleTemperature() *float64 { return validTemperature(smc.ReadTemperature()) }

func sampleFans() []int {
	fans := smc.ReadFanSpeeds()
	for _, speed := range fans {
		if speed < 0 || speed > 20000 {
			return nil
		}
	}
	return fans
}
