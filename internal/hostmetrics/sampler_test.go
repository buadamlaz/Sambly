package hostmetrics

import (
	"context"
	"testing"
	"time"
)

func TestSamplerSnapshotWindowing(t *testing.T) {
	// A 10s tick with 100s retention keeps 10 points; minutes=1 (60s) then
	// asks for the last 6 of them (60s / 10s tick = 6 points) -- same
	// windowing contract as samba.TrafficSampler.
	s := NewSampler(nil, 10*time.Second, 100*time.Second)
	if s.maxHistory != 10 {
		t.Fatalf("expected maxHistory=10, got %d", s.maxHistory)
	}
	base := time.Now()
	for i := 0; i < 10; i++ {
		s.history = append(s.history, Point{At: base.Add(time.Duration(i) * 10 * time.Second), CPUPercent: float64(i)})
	}

	history, _ := s.Snapshot(1)
	if len(history) != 6 {
		t.Fatalf("expected a 6-point slice for minutes=1 at a 10s tick, got %d", len(history))
	}
	if history[len(history)-1].CPUPercent != 9 {
		t.Fatalf("expected the last point to be the most recent (CPUPercent=9), got %v", history[len(history)-1].CPUPercent)
	}
}

func newFakeSampler() *Sampler {
	s := NewSampler(nil, time.Second, time.Hour)
	s.readCPU = func() (CPUTicks, error) { return CPUTicks{}, errNotConfigured }
	s.readMemory = func() (MemoryReading, error) { return MemoryReading{}, errNotConfigured }
	s.readDiskIO = func() (DiskIOTicks, error) { return DiskIOTicks{}, errNotConfigured }
	s.readCPUTemp = func() *TemperatureSensor { return nil }
	s.readChipsetTemp = func() *TemperatureSensor { return nil }
	s.readSessions = func(ctx context.Context) (int, error) { return 0, errNotConfigured }
	return s
}

var errNotConfigured = errTest("not configured by this test")

type errTest string

func (e errTest) Error() string { return string(e) }

func TestSamplerTick_CPUPercentFromDelta(t *testing.T) {
	s := newFakeSampler()
	calls := 0
	ticks := []CPUTicks{
		{Idle: 7000, Total: 10000},
		{Idle: 7500, Total: 11000}, // +1000 total, +500 idle -> 50% busy
	}
	s.readCPU = func() (CPUTicks, error) {
		t := ticks[calls]
		calls++
		return t, nil
	}

	s.Tick(context.Background())
	if got := s.history[0].CPUPercent; got != 0 {
		t.Errorf("first tick (no previous sample) CPUPercent = %v, want 0", got)
	}

	s.Tick(context.Background())
	if got := s.history[1].CPUPercent; got != 50 {
		t.Errorf("second tick CPUPercent = %v, want 50", got)
	}
}

func TestSamplerTick_MemoryPercentIsDirect(t *testing.T) {
	s := newFakeSampler()
	s.readMemory = func() (MemoryReading, error) {
		return MemoryReading{TotalBytes: 1000, UsedBytes: 250}, nil
	}
	s.Tick(context.Background())
	if got := s.history[0].MemPercent; got != 25 {
		t.Errorf("MemPercent = %v, want 25", got)
	}
}

func TestSamplerTick_DiskIOBpsFromDelta(t *testing.T) {
	s := newFakeSampler()
	calls := 0
	samples := []DiskIOTicks{
		{ReadSectors: 100, WriteSectors: 50},
		{ReadSectors: 300, WriteSectors: 250}, // +200 read, +200 write sectors
	}
	s.readDiskIO = func() (DiskIOTicks, error) {
		v := samples[calls]
		calls++
		return v, nil
	}
	s.lastAt = time.Now().Add(-1 * time.Second) // force a deterministic 1s "elapsed" on the very first tick

	s.Tick(context.Background())
	s.Tick(context.Background())

	// 200 sectors * 512 bytes/sector, spread over ~1s (the seeded lastAt
	// only pins the first tick's elapsed time -- assert the ratio instead
	// of an exact number to avoid a flaky test tied to wall-clock timing).
	got := s.history[1].DiskReadBps
	if got <= 0 {
		t.Fatalf("DiskReadBps = %v, want > 0", got)
	}
	if s.history[1].DiskWriteBps != got {
		t.Errorf("DiskWriteBps = %v, want to equal DiskReadBps (%v) since both deltas were 200 sectors)", s.history[1].DiskWriteBps, got)
	}
}

func TestSamplerTick_SessionsHoldsLastKnownOnFailure(t *testing.T) {
	s := newFakeSampler()
	calls := 0
	s.readSessions = func(ctx context.Context) (int, error) {
		calls++
		if calls == 1 {
			return 3, nil
		}
		return 0, errNotConfigured
	}
	s.Tick(context.Background())
	s.Tick(context.Background())
	if len(s.history) != 2 {
		t.Fatalf("expected 2 history points, got %d", len(s.history))
	}
	if s.history[1].Sessions != 3 {
		t.Errorf("second tick Sessions = %d, want 3 (held from the last successful read)", s.history[1].Sessions)
	}
}

func TestSamplerTick_CPUTempNilWhenUnavailable(t *testing.T) {
	s := newFakeSampler() // readCPUTemp already stubbed to return nil
	s.Tick(context.Background())
	if s.history[0].CPUTempC != nil {
		t.Errorf("CPUTempC = %v, want nil (no CPU-temperature driver on this fake host)", *s.history[0].CPUTempC)
	}
}

func TestSamplerTick_CPUTempPopulatedWhenAvailable(t *testing.T) {
	s := newFakeSampler()
	s.readCPUTemp = func() *TemperatureSensor { return &TemperatureSensor{Key: "a", Celsius: 46} }
	s.Tick(context.Background())
	if s.history[0].CPUTempC == nil {
		t.Fatal("CPUTempC = nil, want 46")
	}
	if *s.history[0].CPUTempC != 46 {
		t.Errorf("CPUTempC = %v, want 46", *s.history[0].CPUTempC)
	}
}

func TestSamplerTick_ChipsetTempNilWhenUnavailable(t *testing.T) {
	s := newFakeSampler() // readChipsetTemp already stubbed to return nil -- the common case (most boards)
	s.Tick(context.Background())
	if s.history[0].ChipsetTempC != nil {
		t.Errorf("ChipsetTempC = %v, want nil", *s.history[0].ChipsetTempC)
	}
}

func TestSamplerTick_MainDiskTempNilWhenReaderNotWired(t *testing.T) {
	s := newFakeSampler() // SetMainDiskTempReader never called -- mirrors a fresh NewSampler before main.go wires it
	s.Tick(context.Background())
	if s.history[0].MainDiskTempC != nil {
		t.Errorf("MainDiskTempC = %v, want nil (reader not wired)", *s.history[0].MainDiskTempC)
	}
}

func TestSamplerTick_MainDiskTempUsesWiredReader(t *testing.T) {
	s := newFakeSampler()
	s.SetMainDiskTempReader(func() *float64 { v := 38.5; return &v })
	s.Tick(context.Background())
	if s.history[0].MainDiskTempC == nil {
		t.Fatal("MainDiskTempC = nil, want 38.5")
	}
	if *s.history[0].MainDiskTempC != 38.5 {
		t.Errorf("MainDiskTempC = %v, want 38.5", *s.history[0].MainDiskTempC)
	}
}
