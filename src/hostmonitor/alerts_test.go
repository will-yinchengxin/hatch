package hostmonitor

import (
	"testing"
	"time"

	"hatch/core/config"
)

func TestAlertEvaluator(t *testing.T) {
	s := config.HostAlertSettings{Enabled: true, SustainedSeconds: 10, CooldownMinutes: 1, MemoryPressureAlert: true}.Normalized()
	var evaluator AlertEvaluator
	now := time.Unix(1000, 0)
	hot := 95.0
	temp := Snapshot{CPUTemperature: &hot}
	check := func(offset int, metrics Snapshot, want string) {
		t.Helper()
		alerts := evaluator.Evaluate(now.Add(time.Duration(offset)*time.Second), metrics, s)
		if want == "" && len(alerts) != 0 || want != "" && (len(alerts) != 1 || alerts[0].Kind != want) {
			t.Fatalf("time %d: got %v, want %q", offset, alerts, want)
		}
	}
	check(0, temp, "")
	check(9, temp, "")
	check(10, Snapshot{}, "")
	check(11, temp, "")
	check(21, temp, "cpu_temp")
	check(60, temp, "")
	check(81, temp, "cpu_temp")
	check(82, Snapshot{DiskTotal: 1024, DiskAvailable: 0}, "")
	check(92, Snapshot{DiskTotal: 1024, DiskAvailable: 0}, "disk_low")
	check(93, Snapshot{MemoryPressure: "critical"}, "")
	check(103, Snapshot{MemoryPressure: "critical"}, "mem_pressure")
}

func TestHostAlertSettingsNormalized(t *testing.T) {
	got := (config.HostAlertSettings{CPUTempThresholdC: 150, DiskAvailableMinGB: -2, CooldownMinutes: 999}).Normalized()
	if got.Enabled || got.CPUTempThresholdC != 110 || got.DiskAvailableMinGB != 1 || got.CooldownMinutes != 120 || got.SustainedSeconds != 30 {
		t.Fatalf("normalized settings = %+v", got)
	}
}
