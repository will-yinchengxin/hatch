package hostmonitor

type cpuTicks [4]uint64

type cpuLoad struct {
	total, user, system float64
}

func cpuUsage(previous, current cpuTicks) *float64 {
	load := cpuBreakdown(previous, current)
	if load == nil {
		return nil
	}
	return &load.total
}

func cpuBreakdown(previous, current cpuTicks) *cpuLoad {
	var total, idle uint64
	for index, value := range current {
		if value < previous[index] {
			return nil
		}
		delta := value - previous[index]
		total += delta
		if index == 2 {
			idle = delta
		}
	}
	if total == 0 {
		return nil
	}
	scale := 100 / float64(total)
	return &cpuLoad{
		total:  float64(total-idle) * scale,
		user:   float64(current[0]-previous[0]+current[3]-previous[3]) * scale,
		system: float64(current[1]-previous[1]) * scale,
	}
}
