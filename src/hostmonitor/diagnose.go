package hostmonitor

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"hatch/ai/llm"
)

type HostDiagnosis struct {
	Status      string                `json:"status"`
	Summary     string                `json:"summary"`
	Findings    []DiagnosisFinding    `json:"findings"`
	Suggestions []DiagnosisSuggestion `json:"suggestions"`
	Model       string                `json:"model"`
	GeneratedAt int64                 `json:"generatedAt"`
}

type DiagnosisFinding struct {
	Area     string `json:"area"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
}

type DiagnosisSuggestion struct {
	Title   string `json:"title"`
	Action  string `json:"action"`
	Command string `json:"command,omitempty"`
}

type diagnosticSample struct {
	CPUPercent     *float64         `json:"cpuPercent"`
	CPUTemperature *float64         `json:"cpuTemperature"`
	FanSpeeds      []int            `json:"fanSpeeds"`
	MemoryUsed     uint64           `json:"memoryUsed"`
	MemoryTotal    uint64           `json:"memoryTotal"`
	MemoryPressure string           `json:"memoryPressure"`
	DiskTotal      uint64           `json:"diskTotal"`
	DiskAvailable  uint64           `json:"diskAvailable"`
	Networks       []NetworkCounter `json:"networks"`
	LoadAverage    []float64        `json:"loadAverage"`
	SwapUsed       *uint64          `json:"swapUsed"`
	UptimeSeconds  *int64           `json:"uptimeSeconds"`
}

type diagnosticSpec struct {
	Model  string `json:"model"`
	Chip   string `json:"chip"`
	Cores  string `json:"cores"`
	Memory string `json:"memory"`
	OS     string `json:"os"`
}

type diagnosticProcess struct {
	Name   string  `json:"name"`
	CPU    float64 `json:"cpu"`
	Memory uint64  `json:"memory"`
}

type diagnosticPort struct {
	Process  string `json:"process"`
	Protocol string `json:"protocol"`
	Port     int    `json:"port"`
	Scope    string `json:"scope"`
}

type diagnosticStorageGroup struct {
	Name    string `json:"name"`
	Path    string `json:"path,omitempty"`
	Bytes   uint64 `json:"bytes"`
	Partial bool   `json:"partial"`
}

type diagnosisPayload struct {
	Snapshot diagnosticSample         `json:"snapshot"`
	Hardware diagnosticSpec           `json:"hardware"`
	TopCPU   []diagnosticProcess      `json:"topCPU"`
	TopRAM   []diagnosticProcess      `json:"topMemory"`
	Ports    []diagnosticPort         `json:"listeningPorts"`
	Storage  []diagnosticStorageGroup `json:"storage,omitempty"`
	Focus    string                   `json:"focus,omitempty"`
}

func (a *StorageAnalyzer) CollectDiagnosis(focus string) (string, error) {
	var snapshot Snapshot
	var hardware Hardware
	var processes []Process
	var ports []Port
	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); snapshot = ReadSnapshot() }()
	go func() { defer wg.Done(); hardware, _ = ReadHardware() }()
	go func() { defer wg.Done(); processes, _ = readProcessNames(nil) }()
	go func() { defer wg.Done(); ports, _ = ReadPorts(true) }()
	wg.Wait()
	a.scanMu.Lock()
	storage := a.diagnosticStorage
	a.scanMu.Unlock()
	home, _ := os.UserHomeDir()
	payload, err := json.Marshal(buildDiagnosisPayload(snapshot, hardware, processes, ports, storage, focus, home))
	return string(payload), err
}

func buildDiagnosisPayload(snapshot Snapshot, hardware Hardware, processes []Process, ports []Port, storage []diagnosticStorageGroup, focus, home string) diagnosisPayload {
	payload := diagnosisPayload{
		Snapshot: diagnosticSample{
			CPUPercent: snapshot.CPUPercent, CPUTemperature: snapshot.CPUTemperature, FanSpeeds: snapshot.FanSpeeds,
			MemoryUsed: snapshot.MemoryUsed, MemoryTotal: snapshot.MemoryTotal, MemoryPressure: snapshot.MemoryPressure,
			DiskTotal: snapshot.DiskTotal, DiskAvailable: snapshot.DiskAvailable, Networks: snapshot.Networks,
			LoadAverage: snapshot.LoadAverage, SwapUsed: snapshot.SwapUsed, UptimeSeconds: snapshot.UptimeSeconds,
		},
		Hardware: diagnosticSpec{Model: hardware.Model, Chip: hardware.Chip, Cores: hardware.Cores, Memory: hardware.Memory, OS: hardware.OS},
		Storage:  storage,
	}
	if chars := []rune(redactHostHome(strings.TrimSpace(focus), home)); len(chars) > 0 {
		payload.Focus = string(chars[:min(300, len(chars))])
	}

	var list []diagnosticProcess
	for _, process := range processes {
		list = append(list, diagnosticProcess{filepath.Base(process.Name), process.CPU, process.Memory})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].CPU > list[j].CPU })
	payload.TopCPU = append([]diagnosticProcess{}, list[:min(10, len(list))]...)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Memory > list[j].Memory })
	payload.TopRAM = append([]diagnosticProcess{}, list[:min(10, len(list))]...)
	seen := make(map[diagnosticPort]bool)
	payload.Ports = []diagnosticPort{}
	for _, port := range ports {
		_, number, err := net.SplitHostPort(port.Address)
		value, parseErr := strconv.Atoi(number)
		if err == nil && parseErr == nil && value > 0 && value <= 65535 {
			entry := diagnosticPort{filepath.Base(port.Process), port.Protocol, value, port.Scope}
			if !seen[entry] {
				seen[entry] = true
				payload.Ports = append(payload.Ports, entry)
			}
		}
	}
	return payload
}

func summarizeDiagnosticStorage(report StorageReport, home string) []diagnosticStorageGroup {
	groups := make([]diagnosticStorageGroup, 0, len(report.Groups))
	for _, group := range report.Groups {
		// Group paths are fixed scan roots. Entry paths can contain personal filenames.
		groups = append(groups, diagnosticStorageGroup{group.Name, redactHostHome(group.path, home), group.Bytes, group.Partial})
	}
	return groups
}

var userHomePath = regexp.MustCompile(`(?:/System/Volumes/Data|/private)?/Users/[^/\s"'，。；、）)<>]+`)

func redactHostHome(text, home string) string {
	if home != "" && home != "/" {
		for _, prefix := range []string{"/System/Volumes/Data" + home, "/private" + home, home} {
			text = strings.ReplaceAll(text, prefix+"/", "~/")
			if text == prefix {
				return "~"
			}
		}
	}
	return userHomePath.ReplaceAllString(text, "~")
}

func ParseHostDiagnosis(raw, model string) (HostDiagnosis, error) {
	var result HostDiagnosis
	if err := json.Unmarshal([]byte(llm.ExtractJSONObject(raw)), &result); err != nil {
		return HostDiagnosis{}, fmt.Errorf("AI 返回无法解析: %w", err)
	}
	switch result.Status {
	case "healthy", "attention", "warning":
	default:
		return HostDiagnosis{}, fmt.Errorf("AI 返回了未知的诊断状态")
	}
	if strings.TrimSpace(result.Summary) == "" {
		return HostDiagnosis{}, fmt.Errorf("AI 未返回诊断总结")
	}
	result.Model = model
	result.GeneratedAt = time.Now().UnixMilli()
	return result, nil
}
