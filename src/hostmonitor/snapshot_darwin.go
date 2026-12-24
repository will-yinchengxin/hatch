package hostmonitor

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type Snapshot struct {
	Timestamp       int64            `json:"timestamp"`
	CPUPercent      *float64         `json:"cpuPercent"`
	CPUTemperature  *float64         `json:"cpuTemperature"`
	FanSpeeds       []int            `json:"fanSpeeds"`
	MemoryUsed      uint64           `json:"memoryUsed"`
	MemoryAvailable uint64           `json:"memoryAvailable"`
	MemoryTotal     uint64           `json:"memoryTotal"`
	DiskTotal       uint64           `json:"diskTotal"`
	DiskAvailable   uint64           `json:"diskAvailable"`
	Networks        []NetworkCounter `json:"networks"`
	BatteryPercent  *int             `json:"batteryPercent"`
	BatteryStatus   string           `json:"batteryStatus"`
	CPUUser         *float64         `json:"cpuUser"`
	CPUSystem       *float64         `json:"cpuSystem"`
	LoadAverage     []float64        `json:"loadAverage"`
	UptimeSeconds   *int64           `json:"uptimeSeconds"`
	SwapUsed        *uint64          `json:"swapUsed"`
	SwapTotal       *uint64          `json:"swapTotal"`
	MemoryPressure  string           `json:"memoryPressure"`
	PowerSource     string           `json:"powerSource"`
	BatteryMinutes  *int             `json:"batteryMinutes"`
	Errors          []string         `json:"errors"`
}

func command(timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}

var hostMemoryTotal = sync.OnceValue(func() uint64 {
	total, _ := unix.SysctlUint64("hw.memsize")
	return total
})

var hostBootTime = sync.OnceValue(func() int64 {
	raw, err := unix.SysctlRaw("kern.boottime")
	if err != nil || len(raw) < 8 {
		return 0
	}
	return int64(binary.NativeEndian.Uint64(raw))
})

var powerSourcePattern = regexp.MustCompile(`Now drawing from '([^']+)'`)
var batteryTimePattern = regexp.MustCompile(`(\d+):(\d{2}) remaining`)

type sampleCache[T any] struct {
	mu    sync.Mutex
	until time.Time
	value T
}

func (c *sampleCache[T]) get(ttl time.Duration, read func() T) T {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !time.Now().Before(c.until) {
		c.value = read()
		c.until = time.Now().Add(ttl)
	}
	return c.value
}

func (c *sampleCache[T]) invalidate() {
	if c != nil {
		c.mu.Lock()
		c.until = time.Time{}
		c.mu.Unlock()
	}
}

func copyReading[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

type sensorReader struct {
	mu          sync.Mutex // serialize access to the SMC connection
	temperature sampleCache[*float64]
	fans        sampleCache[[]int]
	readTemp    func() *float64
	readFans    func() []int
}

var sensors = sensorReader{readTemp: sampleTemperature, readFans: sampleFans}

func (s *sensorReader) temperatures() *float64 {
	return copyReading(s.temperature.get(time.Second, func() *float64 { s.mu.Lock(); defer s.mu.Unlock(); return s.readTemp() }))
}

func ReadTemperatures() *float64 { return sensors.temperatures() }

func ReadFans() []int {
	return slices.Clone(sensors.fans.get(time.Second, func() []int { sensors.mu.Lock(); defer sensors.mu.Unlock(); return sensors.readFans() }))
}

func readSensors() (*float64, []int) { return ReadTemperatures(), ReadFans() }

var snapshots, alertSamples sampleCache[Snapshot]

func ReadSnapshot() Snapshot {
	s := snapshots.get(time.Second, collectSnapshot)
	s.CPUPercent = copyReading(s.CPUPercent)
	s.CPUTemperature = copyReading(s.CPUTemperature)
	s.BatteryPercent = copyReading(s.BatteryPercent)
	s.BatteryMinutes = copyReading(s.BatteryMinutes)
	s.CPUUser = copyReading(s.CPUUser)
	s.CPUSystem = copyReading(s.CPUSystem)
	s.UptimeSeconds = copyReading(s.UptimeSeconds)
	s.SwapUsed = copyReading(s.SwapUsed)
	s.SwapTotal = copyReading(s.SwapTotal)
	s.Networks = slices.Clone(s.Networks)
	s.LoadAverage = slices.Clone(s.LoadAverage)
	s.Errors = slices.Clone(s.Errors)
	s.FanSpeeds = slices.Clone(s.FanSpeeds)
	return s
}

func collectSnapshot() Snapshot {
	snapshot := Snapshot{Timestamp: time.Now().UnixMilli(), Errors: []string{}, Networks: []NetworkCounter{}}
	var wg sync.WaitGroup
	var memoryErr, networkErr string
	wg.Add(3)
	go func() {
		defer wg.Done()
		if raw, err := command(3*time.Second, "/usr/bin/pmset", "-g", "batt"); err == nil {
			output := string(raw)
			if percent, status, ok := parseBattery(output); ok {
				snapshot.BatteryPercent, snapshot.BatteryStatus = &percent, status
			}
			if source := powerSourcePattern.FindStringSubmatch(output); len(source) == 2 {
				snapshot.PowerSource = source[1]
			}
			if estimate := batteryTimePattern.FindStringSubmatch(output); len(estimate) == 3 {
				hours, _ := strconv.Atoi(estimate[1])
				minutes, _ := strconv.Atoi(estimate[2])
				total := 60*hours + minutes
				snapshot.BatteryMinutes = &total
			}
		}
	}()
	go func() {
		defer wg.Done()
		data, err := command(5*time.Second, "/usr/bin/vm_stat")
		if err != nil {
			memoryErr = "内存采集失败"
			return
		}
		var parseErr error
		snapshot.MemoryUsed, snapshot.MemoryAvailable, parseErr = parseMemory(string(data))
		if parseErr != nil {
			memoryErr = "内存: " + parseErr.Error()
		}
	}()
	go func() {
		defer wg.Done()
		data, err := command(4*time.Second, "/usr/sbin/netstat", "-ibn")
		if err != nil {
			networkErr = "网络采集失败"
			return
		}
		if counters, err := parseNetworkCounters(string(data)); err == nil {
			snapshot.Networks = counters
		} else {
			networkErr = "网络: " + err.Error()
		}
	}()

	base := readAlertSnapshot()
	snapshot.CPUTemperature, snapshot.MemoryPressure = base.CPUTemperature, base.MemoryPressure
	snapshot.DiskTotal, snapshot.DiskAvailable = base.DiskTotal, base.DiskAvailable
	snapshot.FanSpeeds = ReadFans()
	if load := readCPU(); load != nil {
		snapshot.CPUPercent, snapshot.CPUUser, snapshot.CPUSystem = &load.total, &load.user, &load.system
	}
	snapshot.MemoryTotal = hostMemoryTotal()
	readSystemMetrics(&snapshot)
	if snapshot.DiskTotal == 0 {
		snapshot.Errors = append(snapshot.Errors, "磁盘容量采集失败")
	}
	wg.Wait()
	for _, message := range []string{memoryErr, networkErr} {
		if message != "" {
			snapshot.Errors = append(snapshot.Errors, message)
		}
	}
	return snapshot
}

func readSystemMetrics(snapshot *Snapshot) {
	if boot := hostBootTime(); boot > 0 && boot <= snapshot.Timestamp/1000 {
		uptime := snapshot.Timestamp/1000 - boot
		snapshot.UptimeSeconds = &uptime
	}
	// Darwin loadavg stores three uint32 samples followed by a native long
	// scale on 64-bit macOS. xsw_usage begins with total, available, and used.
	if data, err := unix.SysctlRaw("vm.loadavg"); err == nil && len(data) >= 24 {
		if scale := binary.NativeEndian.Uint64(data[16:]); scale > 0 {
			snapshot.LoadAverage = make([]float64, 3)
			for i := range snapshot.LoadAverage {
				snapshot.LoadAverage[i] = float64(binary.NativeEndian.Uint32(data[i*4:])) / float64(scale)
			}
		}
	}
	if data, err := unix.SysctlRaw("vm.swapusage"); err == nil && len(data) >= 24 {
		total, used := binary.NativeEndian.Uint64(data), binary.NativeEndian.Uint64(data[16:])
		snapshot.SwapTotal, snapshot.SwapUsed = &total, &used
	}

}

func readMemoryPressure() string {
	level, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	if err != nil {
		return ""
	}
	return map[uint32]string{1: "normal", 2: "warning", 4: "critical"}[level]
}

func readDiskCapacity(snapshot *Snapshot) bool {
	var disk unix.Statfs_t
	if err := unix.Statfs("/System/Volumes/Data", &disk); err != nil {
		return false
	}
	snapshot.DiskTotal = disk.Blocks * uint64(disk.Bsize)
	snapshot.DiskAvailable = disk.Bavail * uint64(disk.Bsize)
	return true
}

func readAlertSnapshot() Snapshot {
	s := alertSamples.get(time.Second, func() Snapshot {
		snapshot := Snapshot{MemoryPressure: readMemoryPressure(), CPUTemperature: ReadTemperatures()}
		readDiskCapacity(&snapshot)
		return snapshot
	})
	s.CPUTemperature = copyReading(s.CPUTemperature)
	return s
}

type DisplayInfo struct {
	Name       string `json:"name"`
	Resolution string `json:"resolution"`
}

type Hardware struct {
	Model          string        `json:"model"`
	Chip           string        `json:"chip"`
	Cores          string        `json:"cores"`
	Memory         string        `json:"memory"`
	GPU            string        `json:"gpu"`
	Display        string        `json:"display"`
	Displays       []DisplayInfo `json:"displays"`
	BatteryCycles  string        `json:"batteryCycles"`
	BatteryHealth  string        `json:"batteryHealth"`
	BatteryMaximum string        `json:"batteryMaximum"`
	OS             string        `json:"os"`
}

func ReadHardware() (Hardware, error) {
	data, err := command(25*time.Second, "/usr/sbin/system_profiler", "SPHardwareDataType", "SPDisplaysDataType", "SPPowerDataType", "-json")
	if err != nil {
		return Hardware{}, fmt.Errorf("硬件信息不可用: %w", err)
	}
	var root map[string][]map[string]any
	if err = json.Unmarshal(data, &root); err != nil {
		return Hardware{}, err
	}
	value := func(object map[string]any, key string) string {
		if v, ok := object[key]; ok {
			return fmt.Sprint(v)
		}
		return ""
	}
	result := Hardware{}
	if list := root["SPHardwareDataType"]; len(list) > 0 {
		result.Model = value(list[0], "machine_name")
		result.Chip = value(list[0], "chip_type")
		result.Cores = value(list[0], "number_processors")
		result.Memory = value(list[0], "physical_memory")
	}
	for _, gpu := range root["SPDisplaysDataType"] {
		if model := value(gpu, "sppci_model"); model != "" {
			if result.GPU != "" {
				result.GPU += " / "
			}
			result.GPU += model
		}
		displays, _ := gpu["spdisplays_ndrvs"].([]any)
		for _, raw := range displays {
			display, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			info := DisplayInfo{Name: value(display, "_name"), Resolution: value(display, "_spdisplays_pixels")}
			if info.Resolution == "" {
				info.Resolution = value(display, "spdisplays_resolution")
			}
			if result.Display == "" {
				result.Display = info.Resolution
			}
			result.Displays = append(result.Displays, info)
		}
	}
	if list := root["SPPowerDataType"]; len(list) > 0 {
		if health, ok := list[0]["sppower_battery_health_info"].(map[string]any); ok {
			result.BatteryCycles = value(health, "sppower_battery_cycle_count")
			result.BatteryHealth = value(health, "sppower_battery_health")
			result.BatteryMaximum = value(health, "sppower_battery_health_maximum_capacity")
		}
	}
	if version, versionErr := command(3*time.Second, "/usr/bin/sw_vers", "-productVersion"); versionErr == nil {
		result.OS = strings.TrimSpace(string(version))
	}
	return result, nil
}
