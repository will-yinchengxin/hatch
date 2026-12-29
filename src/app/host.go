package app

import (
	"context"
	"fmt"
	"path/filepath"

	"hatch/core/config"
	"hatch/core/macos"
	"hatch/hostmonitor"
	"hatch/workbench/executor"

	"golang.org/x/sys/unix"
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

func (a *App) StartHostWake(opts hostmonitor.WakeStartOptions) (hostmonitor.CaffeinateStatus, error) {
	return a.hostCaffeinate.StartWake(opts, a.hostWakeChanged)
}

// Observe session transitions (including automatic expiry) without polling
// Status during close, which can expire a lease and run system commands.
func (a *App) hostWakeChanged(status hostmonitor.CaffeinateStatus) {
	a.mu.Lock()
	if status.Revision > a.wakeRevision {
		a.wakeRevision = status.Revision
		a.wakeActive = status.Active
	}
	a.mu.Unlock()
	a.emit("host:caffeinate:changed", status)
}

func (a *App) StopHostCaffeinate() (hostmonitor.CaffeinateStatus, error) {
	return a.hostCaffeinate.Stop()
}

func (a *App) SetHostWakeDisplay(preventDisplay bool) (hostmonitor.CaffeinateStatus, error) {
	return a.hostCaffeinate.SetDisplay(preventDisplay)
}

func (a *App) SetHostWakeLidSleep(preventLidSleep bool) (hostmonitor.CaffeinateStatus, error) {
	return a.hostCaffeinate.SetLidSleep(preventLidSleep)
}

// These system-wide operations can also run without a session callback.
func (a *App) emitHostWake(status hostmonitor.CaffeinateStatus, err error) (hostmonitor.CaffeinateStatus, error) {
	a.hostWakeChanged(status)
	return status, err
}

func (a *App) RestoreHostSystemSleep() (hostmonitor.CaffeinateStatus, error) {
	return a.emitHostWake(a.hostCaffeinate.RestoreSystemSleep())
}

func (a *App) InstallHostLidSleepHelper() (hostmonitor.CaffeinateStatus, error) {
	return a.emitHostWake(a.hostCaffeinate.InstallLidSleepHelper())
}

func (a *App) UninstallHostLidSleepHelper() (hostmonitor.CaffeinateStatus, error) {
	return a.emitHostWake(a.hostCaffeinate.UninstallLidSleepHelper())
}

func (a *App) DiagnoseHostWake() hostmonitor.WakeDebugReport {
	return a.hostCaffeinate.Diagnose()
}

func (a *App) GetHostAlertSettings() config.HostAlertSettings {
	a.waitReady()
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg.Host.Alerts.Normalized()
}

func (a *App) SaveHostAlertSettings(settings config.HostAlertSettings) (config.HostAlertSettings, error) {
	if err := a.waitReady(); err != nil {
		return config.HostAlertSettings{}, err
	}
	a.configMu.Lock()
	defer a.configMu.Unlock()
	a.mu.RLock()
	shuttingDown := a.shuttingDown
	next := a.cfg.Clone()
	a.mu.RUnlock()
	previous := next.Host.Alerts.Normalized()
	if shuttingDown {
		return previous, fmt.Errorf("Hatch 正在退出")
	}
	settings = settings.Normalized()
	next.Host.Alerts = settings
	if err := a.commitConfig(next); err != nil {
		return previous, err
	}
	if previous != settings {
		a.mu.Lock()
		a.syncHostAlertsLocked()
		a.mu.Unlock()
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
		enabled := !a.shuttingDown
		a.mu.RUnlock()
		if ctx.Err() == nil && enabled {
			macos.Notify("Hatch 主机异常通知", alert.Message)
			a.emit("host:alert", alert)
		}
	})
}

func (a *App) GetHostProcessesTop(limit int) ([]hostmonitor.ProcessInfo, error) {
	read := a.processReader
	if read == nil {
		read = hostmonitor.ReadProcesses
	}
	rows, err := read()
	if err != nil {
		return nil, err
	}
	return hostmonitor.TopProcesses(rows, limit), nil
}
