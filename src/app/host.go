package app

import (
	"context"
	"fmt"
	"path/filepath"

	"golang.org/x/sys/unix"
	"hatch/core/config"
	"hatch/core/macos"
	"hatch/workbench/executor"

	"hatch/hostmonitor"
)

func (a *App) GetHostSnapshot() hostmonitor.Snapshot {
	return hostmonitor.ReadSnapshot()
}

func (a *App) GetHostHardware() (hostmonitor.Hardware, error) {
	return hostmonitor.ReadHardware()
}

func (a *App) GetHostPorts() ([]hostmonitor.Port, error) {
	return a.GetHostPortsByProtocol(false)
}

func (a *App) GetHostPortsByProtocol(includeUDP bool) ([]hostmonitor.Port, error) {
	ports, err := hostmonitor.ReadPorts(includeUDP)
	if err != nil {
		return nil, err
	}
	tracked := make(map[int]string)
	for path, service := range a.serviceSnapshot() {
		if status, pid := service.Status(); status == executor.StatusRunning && pid > 0 {
			tracked[pid] = filepath.Base(path)
		}
	}
	for i := range ports {
		port := &ports[i]
		port.Service = tracked[port.PID]
		if port.Service == "" && len(tracked) > 0 {
			if group, err := unix.Getpgid(port.PID); err == nil {
				port.Service = tracked[group]
			}
		}
	}
	return ports, nil
}

func (a *App) GetHostProcesses() ([]hostmonitor.Process, error) {
	return hostmonitor.ReadProcesses()
}

func (a *App) KillHostProcess(pid int, startToken string) error {
	return hostmonitor.TerminateProcess(pid, startToken)
}

func (a *App) RevealHostPath(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("路径不可用")
	}
	return macos.Reveal(path)
}

// AnalyzeHostStorage remains available for older binding consumers.
// Deprecated: use ScanHostStorage for grouped inventory.
func (a *App) AnalyzeHostStorage() ([]hostmonitor.StorageEntry, error) {
	if !a.hostStorageAnalysisLock.TryLock() {
		return nil, fmt.Errorf("磁盘分析正在进行")
	}
	defer a.hostStorageAnalysisLock.Unlock()
	return hostmonitor.AnalyzeHostStorage()
}

func (a *App) ScanHostStorage() (hostmonitor.StorageReport, error) {
	return a.hostStorageAnalyzer.Scan(func(progress hostmonitor.StorageProgress) {
		a.emit("host:storage:progress", progress)
	})
}

func (a *App) CancelHostStorageScan() { a.hostStorageAnalyzer.CancelScan() }

func (a *App) PreviewHostStorageCleanup(scanID string, ids []string) (hostmonitor.StorageCleanupPreview, error) {
	return a.hostStorageAnalyzer.Preview(scanID, ids)
}

func (a *App) ApplyHostStorageCleanup(token string) ([]hostmonitor.StorageCleanupResult, error) {
	return a.hostStorageAnalyzer.Apply(token)
}

func (a *App) RunHostDiskBenchmark() (hostmonitor.DiskBenchmark, error) {
	if !a.hostDiskBenchmarkLock.TryLock() {
		return hostmonitor.DiskBenchmark{}, fmt.Errorf("磁盘测速正在进行")
	}
	defer a.hostDiskBenchmarkLock.Unlock()
	return hostmonitor.BenchmarkDisk()
}

func (a *App) RunHostNetworkBenchmark() (hostmonitor.NetworkQuality, error) {
	if !a.hostNetworkBenchmarkLock.TryLock() {
		return hostmonitor.NetworkQuality{}, fmt.Errorf("网络测速正在进行")
	}
	defer a.hostNetworkBenchmarkLock.Unlock()
	return hostmonitor.MeasureNetwork()
}

func (a *App) GetHostNetworkSummary() (hostmonitor.NetworkSummary, error) {
	return hostmonitor.ReadNetworkSummary()
}

func (a *App) GetHostCaffeinateStatus() hostmonitor.CaffeinateStatus {
	return a.hostCaffeinate.Status()
}

func (a *App) StartHostCaffeinate(durationSec int, preventDisplay bool) (hostmonitor.CaffeinateStatus, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.shuttingDown {
		return hostmonitor.CaffeinateStatus{}, fmt.Errorf("Hatch 正在退出")
	}
	return a.hostCaffeinate.Start(durationSec, preventDisplay, func(status hostmonitor.CaffeinateStatus) {
		a.emit("host:caffeinate:changed", status)
	})
}

func (a *App) StopHostCaffeinate() hostmonitor.CaffeinateStatus {
	return a.hostCaffeinate.Stop()
}

func (a *App) GetHostAmphetamineStatus() (hostmonitor.AmphetamineStatus, error) {
	return hostmonitor.InspectAmphetamine()
}

func (a *App) StartHostAmphetamine(opts hostmonitor.AmphetamineStartOptions) (hostmonitor.AmphetamineStatus, error) {
	return a.emitAmphetamineChange(hostmonitor.StartAmphetamine(opts))
}

func (a *App) StopHostAmphetamine() (hostmonitor.AmphetamineStatus, error) {
	return a.emitAmphetamineChange(hostmonitor.StopAmphetamine())
}

func (a *App) SetHostAmphetamineClosedDisplay(enabled bool) (hostmonitor.AmphetamineStatus, error) {
	return a.emitAmphetamineChange(hostmonitor.SetAmphetamineClosedDisplay(enabled))
}

func (a *App) SetHostAmphetamineDisplaySleep(allowed bool) (hostmonitor.AmphetamineStatus, error) {
	return a.emitAmphetamineChange(hostmonitor.SetAmphetamineDisplaySleep(allowed))
}

func (a *App) DiagnoseHostAmphetamine() (hostmonitor.AmphetamineDebugReport, error) {
	return hostmonitor.DiagnoseAmphetamine()
}

func (a *App) OpenHostAmphetamine(action string) error {
	return hostmonitor.OpenAmphetamineAction(action)
}

func (a *App) emitAmphetamineChange(status hostmonitor.AmphetamineStatus, err error) (hostmonitor.AmphetamineStatus, error) {
	if status.CheckedAt > 0 {
		a.emit("host:amphetamine:changed", status)
	}
	return status, err
}

func (a *App) GetHostAlertSettings() config.HostAlertSettings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.Host.Alerts.Normalized()
}

func (a *App) SaveHostAlertSettings(settings config.HostAlertSettings) (config.HostAlertSettings, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.shuttingDown {
		return a.cfg.Host.Alerts.Normalized(), fmt.Errorf("Hatch 正在退出")
	}
	previous := a.cfg.Host.Alerts
	settings = settings.Normalized()
	a.cfg.Host.Alerts = settings
	if err := a.cfg.Save(); err != nil {
		a.cfg.Host.Alerts = previous
		return previous.Normalized(), err
	}
	if previous.Normalized() != settings {
		a.syncHostAlertsLocked()
	}
	return settings, nil
}

func (a *App) TestHostAlertNotification() error {
	return macos.NotifyChecked("Hatch 主机异常通知", "这是一条测试通知。")
}

// syncHostAlertsLocked runs with a.mu held or during startup.
func (a *App) syncHostAlertsLocked() {
	if a.hostAlertsCancel != nil {
		a.hostAlertsCancel()
		a.hostAlertsCancel = nil
	}
	settings := a.cfg.Host.Alerts.Normalized()
	if !settings.Enabled || a.ctx == nil || a.shuttingDown {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.hostAlertsCancel = cancel
	go hostmonitor.MonitorAlerts(ctx, settings, func(alert hostmonitor.Alert) {
		a.mu.RLock()
		defer a.mu.RUnlock()
		if ctx.Err() == nil && !a.shuttingDown {
			macos.Notify("Hatch 主机异常通知", alert.Message)
			a.emit("host:alert", alert)
		}
	})
}
