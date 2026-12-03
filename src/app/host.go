package app

import (
	"fmt"

	"hatch/hostmonitor"
)

func (a *App) GetHostSnapshot() hostmonitor.Snapshot {
	return hostmonitor.ReadSnapshot()
}

func (a *App) GetHostHardware() (hostmonitor.Hardware, error) {
	return hostmonitor.ReadHardware()
}

func (a *App) GetHostPorts() ([]hostmonitor.Port, error) {
	return hostmonitor.ReadPorts()
}

func (a *App) AnalyzeHostStorage() ([]hostmonitor.StorageEntry, error) {
	if !a.hostStorageAnalysisLock.TryLock() {
		return nil, fmt.Errorf("磁盘分析正在进行")
	}
	defer a.hostStorageAnalysisLock.Unlock()
	return hostmonitor.AnalyzeHostStorage()
}

func (a *App) ScanHostStorage() (hostmonitor.StorageReport, error) {
	return a.hostStorageAnalyzer.Scan()
}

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
