package hostmetrics

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/buadamlaz/sambly/internal/samba"
)

// Point is one tick's worth of host metrics, mirroring the shape of
// samba.TrafficPoint (see nettraffic_sampler.go) so the two samplers read
// the same way. The three temperature fields are pointers: nil means this
// host simply doesn't expose that category (no known CPU-temperature
// driver, no PCH driver, or the root disk isn't found in SMART) -- never a
// fabricated 0.
type Point struct {
	At            time.Time
	CPUPercent    float64
	MemPercent    float64
	DiskReadBps   float64
	DiskWriteBps  float64
	Sessions      int
	CPUTempC      *float64
	ChipsetTempC  *float64
	MainDiskTempC *float64
}

// Sampler periodically reads CPU/memory/disk-I/O/session-count/temperature
// data and keeps a rolling in-memory window, same pattern as
// samba.TrafficSampler: nothing persisted, history resets on restart, a
// single failed read degrades that one tick rather than breaking the
// series.
type Sampler struct {
	mu           sync.Mutex
	logger       *slog.Logger
	tickInterval time.Duration
	maxHistory   int

	history []Point

	prevCPU     CPUTicks
	havePrevCPU bool
	prevDiskIO  DiskIOTicks
	haveDiskIO  bool
	lastAt      time.Time

	memTotalBytes uint64

	// Reader seams -- default to the real /proc + /sys + smbstatus readers
	// in NewSampler, overridable in tests so Tick's delta/percentage math
	// can be exercised with fixed sequences of values instead of the real
	// host's own live, non-deterministic /proc contents.
	readCPU         func() (CPUTicks, error)
	readMemory      func() (MemoryReading, error)
	readDiskIO      func() (DiskIOTicks, error)
	readSessions    func(ctx context.Context) (int, error)
	readCPUTemp     func() *TemperatureSensor
	readChipsetTemp func() *TemperatureSensor
	// readMainDiskTemp has no real default -- it needs the SMART sampler,
	// which lives in a different package (samba) and is constructed
	// separately in cmd/sambly/main.go. Nil (the NewSampler default) means
	// "not wired up," reported the same as "host doesn't expose this,"
	// which is accurate until main.go calls SetMainDiskTempReader.
	readMainDiskTemp func() *float64
}

// NewSampler builds a sampler that ticks every tickInterval and retains up
// to `retention` worth of history (e.g. 2*time.Second and time.Hour keep
// the last hour at 2s resolution, matching samba.NewTrafficSampler's own
// retention so the Monitoring screen's range picker behaves identically
// across every chart).
func NewSampler(logger *slog.Logger, tickInterval, retention time.Duration) *Sampler {
	maxHistory := int(retention / tickInterval)
	if maxHistory < 1 {
		maxHistory = 1
	}
	return &Sampler{
		logger:          logger,
		tickInterval:    tickInterval,
		maxHistory:      maxHistory,
		readCPU:         ReadCPUTicks,
		readMemory:      ReadMemory,
		readDiskIO:      ReadDiskIOTicks,
		readSessions:    readSessionCount,
		readCPUTemp:     ReadCPUTemperature,
		readChipsetTemp: ReadChipsetTemperature,
	}
}

// SetMainDiskTempReader wires the "main disk" temperature category to a
// real source -- cmd/sambly/main.go calls this with a closure over the
// SMART sampler (matching the root disk device from RootDiskDevice against
// SMART's own device list), since internal/hostmetrics has no direct
// dependency on internal/samba's SMART code. Call it before Run.
func (s *Sampler) SetMainDiskTempReader(fn func() *float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readMainDiskTemp = fn
}

// readSessionCount is the real implementation of the readSessions seam:
// the live smbstatus session count, same source the Sessions screen uses.
func readSessionCount(ctx context.Context) (int, error) {
	st, err := samba.GetSmbStatus(ctx)
	if err != nil {
		return 0, err
	}
	return len(st.Sessions), nil
}

// Tick takes one measurement and folds it into the history.
func (s *Sampler) Tick(ctx context.Context) {
	now := time.Now()

	s.mu.Lock()
	defer s.mu.Unlock()

	elapsed := now.Sub(s.lastAt).Seconds()
	if s.lastAt.IsZero() || elapsed <= 0 {
		elapsed = 1
	}
	s.lastAt = now

	point := Point{At: now}

	if cpu, err := s.readCPU(); err == nil {
		if s.havePrevCPU && cpu.Total > s.prevCPU.Total {
			deltaTotal := cpu.Total - s.prevCPU.Total
			deltaIdle := cpu.Idle - s.prevCPU.Idle
			if deltaIdle > deltaTotal {
				deltaIdle = deltaTotal
			}
			point.CPUPercent = float64(deltaTotal-deltaIdle) / float64(deltaTotal) * 100
		}
		s.prevCPU = cpu
		s.havePrevCPU = true
	} else if s.logger != nil {
		s.logger.Debug("hostmetrics sampler: reading cpu ticks", "error", err)
	}

	if mem, err := s.readMemory(); err == nil {
		s.memTotalBytes = mem.TotalBytes
		if mem.TotalBytes > 0 {
			point.MemPercent = float64(mem.UsedBytes) / float64(mem.TotalBytes) * 100
		}
	} else if s.logger != nil {
		s.logger.Debug("hostmetrics sampler: reading memory", "error", err)
	}

	if io, err := s.readDiskIO(); err == nil {
		if s.haveDiskIO {
			if io.ReadSectors >= s.prevDiskIO.ReadSectors {
				point.DiskReadBps = float64(io.ReadSectors-s.prevDiskIO.ReadSectors) * diskSectorBytes / elapsed
			}
			if io.WriteSectors >= s.prevDiskIO.WriteSectors {
				point.DiskWriteBps = float64(io.WriteSectors-s.prevDiskIO.WriteSectors) * diskSectorBytes / elapsed
			}
		}
		s.prevDiskIO = io
		s.haveDiskIO = true
	} else if s.logger != nil {
		s.logger.Debug("hostmetrics sampler: reading disk io ticks", "error", err)
	}

	if n, err := s.readSessions(ctx); err == nil {
		point.Sessions = n
	} else if len(s.history) > 0 {
		// Hold the last known count on one failed smbstatus call rather
		// than reporting a bogus drop to zero.
		point.Sessions = s.history[len(s.history)-1].Sessions
	}

	if s.readCPUTemp != nil {
		if sensor := s.readCPUTemp(); sensor != nil {
			v := sensor.Celsius
			point.CPUTempC = &v
		}
	}
	if s.readChipsetTemp != nil {
		if sensor := s.readChipsetTemp(); sensor != nil {
			v := sensor.Celsius
			point.ChipsetTempC = &v
		}
	}
	if s.readMainDiskTemp != nil {
		point.MainDiskTempC = s.readMainDiskTemp()
	}

	s.history = append(s.history, point)
	if len(s.history) > s.maxHistory {
		s.history = s.history[len(s.history)-s.maxHistory:]
	}
}

// Run drives Tick on the sampler's own tick interval until ctx is
// cancelled. Call it once in its own goroutine for the lifetime of the
// server.
func (s *Sampler) Run(ctx context.Context) {
	s.Tick(ctx) // seed a first point immediately rather than waiting a full interval
	ticker := time.NewTicker(s.tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Tick(ctx)
		}
	}
}

// Snapshot returns up to the last `minutes` of history (minutes <= 0 means
// everything retained) and the last known total memory size (so a caller
// can report a used-bytes figure alongside the percent history).
func (s *Sampler) Snapshot(minutes int) (history []Point, memTotalBytes uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := len(s.history)
	if minutes > 0 {
		if want := int(time.Duration(minutes) * time.Minute / s.tickInterval); want < n {
			n = want
		}
	}
	history = make([]Point, n)
	copy(history, s.history[len(s.history)-n:])

	return history, s.memTotalBytes
}
