package samba

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// smartVersionCheckTimeout is short and deliberately independent of
// smartctlTimeout above -- this just confirms the binary exists and runs
// at all, it never touches a device.
const smartVersionCheckTimeout = 5 * time.Second

// SMARTSampler owns S.M.A.R.T. disk-health data end to end: whether
// smartctl is installed, the list of discovered devices, and each one's
// most recently read health. It refreshes on its own schedule (see
// NewSMARTSampler) rather than on every API request -- probing every disk
// can take real seconds per disk (a spun-down drive has to wake up first),
// which would make GET /api/v1/samba/smart an unpredictably slow request
// if it ran smartctl synchronously. A dedicated mutex (separate from any
// other sampler's) means a slow scan here can never block the network
// traffic sampler or vice versa.
type SMARTSampler struct {
	mu        sync.Mutex
	installed bool
	scanned   bool // true once at least one full scan has completed
	scannedAt time.Time
	devices   []SMARTDevice

	logger   *slog.Logger
	interval time.Duration
}

// NewSMARTSampler builds a sampler that rescans every interval (30 minutes
// per the implementation spec -- SMART health changes slowly, unlike
// network throughput, so there is no benefit to a tighter loop).
func NewSMARTSampler(logger *slog.Logger, interval time.Duration) *SMARTSampler {
	return &SMARTSampler{logger: logger, interval: interval}
}

// Tick performs one full scan: confirm smartctl is usable, discover every
// physical disk, and read each one. A missing smartctl or a discovery
// failure both degrade to an empty, "not installed"/logged result rather
// than panicking or leaving the previous (possibly now-stale) cache in
// place silently forever -- this is diagnostic telemetry, not a load-
// bearing signal.
func (s *SMARTSampler) Tick(ctx context.Context) {
	if _, _, err := run(ctx, smartVersionCheckTimeout, "smartctl", "--version"); errors.Is(err, ErrNotInstalled) {
		s.mu.Lock()
		s.installed = false
		s.devices = nil
		s.scanned = true
		s.scannedAt = time.Now()
		s.mu.Unlock()
		return
	}

	devices, err := DiscoverBlockDevices()
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("smart sampler: discovering block devices", "error", err)
		}
		s.mu.Lock()
		s.installed = true
		s.scanned = true
		s.scannedAt = time.Now()
		s.mu.Unlock()
		return
	}

	results := make([]SMARTDevice, 0, len(devices))
	for _, dev := range devices {
		results = append(results, ReadSMARTDevice(ctx, dev))
	}

	s.mu.Lock()
	s.installed = true
	s.devices = results
	s.scanned = true
	s.scannedAt = time.Now()
	s.mu.Unlock()
}

// Snapshot returns the most recently completed scan. loading is true only
// before the very first scan has finished (a fresh process start); every
// call after that returns the last completed scan immediately, even while
// a new one is in flight in the background.
func (s *SMARTSampler) Snapshot() (devices []SMARTDevice, installed bool, loading bool, scannedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	devices = append([]SMARTDevice(nil), s.devices...)
	return devices, s.installed, !s.scanned, s.scannedAt
}

// Run drives Tick on the sampler's own interval until ctx is cancelled.
// The first scan happens immediately in this same background goroutine
// (never blocking server startup) rather than waiting a full interval.
func (s *SMARTSampler) Run(ctx context.Context) {
	s.Tick(ctx)
	ticker := time.NewTicker(s.interval)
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
