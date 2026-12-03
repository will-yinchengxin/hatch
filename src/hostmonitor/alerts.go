package hostmonitor

import (
	"context"
	"fmt"
	"time"

	"hatch/core/config"
)

type Alert struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

type alertState struct {
	breachSince time.Time
	lastSent    time.Time
}

// AlertEvaluator retains independent breach windows and cooldowns per metric.
type AlertEvaluator struct {
	cpu, disk, memory alertState
}

func (e *AlertEvaluator) Evaluate(now time.Time, snapshot Snapshot, s config.HostAlertSettings) []Alert {
	if !s.Enabled {
		*e = AlertEvaluator{}
		return nil
	}
	s = s.Normalized()
	var alerts []Alert
	if e.cpu.trigger(now, snapshot.CPUTemperature != nil && *snapshot.CPUTemperature >= float64(s.CPUTempThresholdC), s) {
		alerts = append(alerts, Alert{"cpu_temp", fmt.Sprintf("CPU 温度持续偏高（%.1f °C）", *snapshot.CPUTemperature)})
	}
	if e.disk.trigger(now, snapshot.DiskTotal > 0 && snapshot.DiskAvailable < uint64(s.DiskAvailableMinGB)<<30, s) {
		alerts = append(alerts, Alert{"disk_low", fmt.Sprintf("磁盘可用空间低于 %d GiB（剩余 %.1f GiB）", s.DiskAvailableMinGB, float64(snapshot.DiskAvailable)/(1<<30))})
	}
	if e.memory.trigger(now, s.MemoryPressureAlert && snapshot.MemoryPressure == "critical", s) {
		alerts = append(alerts, Alert{"mem_pressure", "内存压力持续处于紧急状态"})
	}
	return alerts
}

func (s *alertState) trigger(now time.Time, breached bool, settings config.HostAlertSettings) bool {
	if !breached {
		s.breachSince = time.Time{}
		return false
	}
	if s.breachSince.IsZero() {
		s.breachSince = now
	}
	if now.Sub(s.breachSince) < time.Duration(settings.SustainedSeconds)*time.Second ||
		(!s.lastSent.IsZero() && now.Sub(s.lastSent) < time.Duration(settings.CooldownMinutes)*time.Minute) {
		return false
	}
	s.lastSent = now
	return true
}

func MonitorAlerts(ctx context.Context, settings config.HostAlertSettings, notify func(Alert)) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var evaluator AlertEvaluator
	for ctx.Err() == nil {
		snapshot := readAlertSnapshot()
		for _, alert := range evaluator.Evaluate(time.Now(), snapshot, settings) {
			if ctx.Err() == nil {
				notify(alert)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
