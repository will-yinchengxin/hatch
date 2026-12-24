package hostmonitor

import (
	"math"
	"os"
	"sync"
	"sync/atomic"
	"testing"
)

func TestValidateTemperature(t *testing.T) {
	for _, value := range []float64{0, -1, 150, math.NaN(), math.Inf(1)} {
		if validTemperature(value) != nil {
			t.Fatalf("invalid temperature %v", value)
		}
	}
	if value := validTemperature(42.5); value == nil || *value != 42.5 {
		t.Fatalf("valid temperature: %v", value)
	}
}

func TestLiveSensors(t *testing.T) {
	if os.Getenv("HATCH_TEST_LIVE_SENSORS") != "1" {
		t.Skip("live sensor test is opt-in")
	}
	temperature, fans := readSensors()
	if temperature == nil {
		t.Fatal("CPU temperature unavailable")
	}
	if len(fans) == 0 {
		t.Fatal("fan speeds unavailable")
	}
	t.Logf("temperature=%.1f C fans=%v rpm", *temperature, fans)
}

func TestTemperatureOnlyCoalesces(t *testing.T) {
	var calls atomic.Int32
	s := sensorReader{readTemp: func() *float64 { calls.Add(1); return validTemperature(45) }, readFans: func() []int { panic("unexpected fan access") }}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := s.temperatures()
			if v == nil || *v != 45 {
				t.Error("temperature")
				return
			}
			*v = 0
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	s.temperature.invalidate()
	s.readTemp = func() *float64 { return nil }
	if s.temperatures() != nil {
		t.Fatal("unsupported temperature fabricated")
	}
}
