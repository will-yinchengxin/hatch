package config

type HostSettings struct {
	Alerts HostAlertSettings `json:"alerts,omitempty"`
}

type HostAlertSettings struct {
	Enabled             bool `json:"enabled"`
	CPUTempThresholdC   int  `json:"cpuTempThresholdC"`
	DiskAvailableMinGB  int  `json:"diskAvailableMinGB"`
	MemoryPressureAlert bool `json:"memoryPressureAlert"`
	SustainedSeconds    int  `json:"sustainedSeconds"`
	CooldownMinutes     int  `json:"cooldownMinutes"`
}

func (s HostAlertSettings) Normalized() HostAlertSettings {
	normalize := func(value, fallback, lower, upper int) int {
		if value == 0 {
			return fallback
		}
		return min(max(value, lower), upper)
	}
	s.CPUTempThresholdC = normalize(s.CPUTempThresholdC, 90, 60, 110)
	s.DiskAvailableMinGB = normalize(s.DiskAvailableMinGB, 15, 1, 500)
	s.SustainedSeconds = normalize(s.SustainedSeconds, 30, 10, 300)
	s.CooldownMinutes = normalize(s.CooldownMinutes, 15, 1, 120)
	return s
}
