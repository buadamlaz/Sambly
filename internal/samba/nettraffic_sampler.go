package samba

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// TrafficPoint is one aggregate SMB throughput measurement.
type TrafficPoint struct {
	At    time.Time `json:"at"`
	RxBps float64   `json:"rx_bps"`
	TxBps float64   `json:"tx_bps"`
}

// TrafficSampler periodically diffs SMB socket byte counters to produce a
// live throughput series. It holds a rolling in-memory window (see
// retention passed to NewTrafficSampler); nothing is persisted, so history
// resets on every restart. The Dashboard's Network card only displays a
// short recent slice of this (its own compact sparkline), but the full
// window is kept so a future Monitoring screen can offer a longer
// look-back (5/10/30/60 min) over the same data without resampling.
type TrafficSampler struct {
	mu           sync.Mutex
	prev         map[string]SocketSample
	lastAt       time.Time
	history      []TrafficPoint
	logger       *slog.Logger
	tickInterval time.Duration
	maxHistory   int // computed from the retention duration passed to NewTrafficSampler

	lastErr              string // non-empty if the most recent tick's ReadSMBSockets failed
	lastSampleCount      int    // established SMB sockets seen on the most recent successful tick
	lastTotalEstablished int    // established TCP sockets of any kind ss reported -- see ReadSMBSockets
	loggedErr            string // last error message already logged, so a persistent failure doesn't spam every 2s
}

// NewTrafficSampler builds a sampler that ticks every tickInterval and
// retains up to `retention` worth of history (e.g. 2*time.Second and
// time.Hour keep the last hour at 2s resolution -- ~1800 small structs,
// well under 100KB).
func NewTrafficSampler(logger *slog.Logger, tickInterval, retention time.Duration) *TrafficSampler {
	maxHistory := int(retention / tickInterval)
	if maxHistory < 1 {
		maxHistory = 1
	}
	return &TrafficSampler{
		prev:         make(map[string]SocketSample),
		logger:       logger,
		tickInterval: tickInterval,
		maxHistory:   maxHistory,
	}
}

// Tick takes one measurement and folds it into the history. It degrades on
// error (e.g. ss missing, or lacking the privilege to read another
// process's socket byte counters) by recording a zero point rather than
// breaking the series -- this is dashboard telemetry, not a load-bearing
// signal -- but the failure itself is logged (once, not every tick) and
// surfaced through Snapshot so it's diagnosable without shell access.
func (t *TrafficSampler) Tick(ctx context.Context) {
	samples, totalEstablished, err := ReadSMBSockets(ctx)
	now := time.Now()

	t.mu.Lock()
	defer t.mu.Unlock()

	if err != nil {
		t.lastErr = err.Error()
		if t.logger != nil && t.lastErr != t.loggedErr {
			t.logger.Warn("network traffic sampler: reading SMB sockets", "error", err)
			t.loggedErr = t.lastErr
		}
	} else {
		t.lastErr = ""
		t.loggedErr = ""
		t.lastSampleCount = len(samples)
		t.lastTotalEstablished = totalEstablished
	}

	elapsed := now.Sub(t.lastAt).Seconds()
	if t.lastAt.IsZero() || elapsed <= 0 {
		elapsed = 1
	}

	var rxDelta, txDelta uint64
	if err == nil {
		current := make(map[string]SocketSample, len(samples))
		for _, cur := range samples {
			current[cur.Key] = cur
			prev, ok := t.prev[cur.Key]
			if !ok {
				// New connection this tick -- its counters already include
				// everything transferred before we started watching it, so
				// counting them now would report a bogus burst. Wait for
				// the next tick's delta instead.
				continue
			}
			// A same-key counter smaller than before means the socket was
			// replaced (a fast disconnect/reconnect reusing the same
			// ephemeral port) -- skip it rather than underflowing.
			if cur.RxBytes >= prev.RxBytes {
				rxDelta += cur.RxBytes - prev.RxBytes
			}
			if cur.TxBytes >= prev.TxBytes {
				txDelta += cur.TxBytes - prev.TxBytes
			}
		}
		t.prev = current
	}
	t.lastAt = now

	t.history = append(t.history, TrafficPoint{
		At:    now,
		RxBps: float64(rxDelta) / elapsed,
		TxBps: float64(txDelta) / elapsed,
	})
	if len(t.history) > t.maxHistory {
		t.history = t.history[len(t.history)-t.maxHistory:]
	}
}

// Snapshot returns the most recent point, the peak combined (rx+tx)
// throughput observed across the *entire* retained window (not just the
// slice returned here -- e.g. the Dashboard asks for a 10-minute slice to
// draw its sparkline but still wants a full-hour peak in its corner
// readout), and up to the last `minutes` of history (clamped to whatever
// is actually retained; minutes <= 0 means "everything retained").
//
// lastErr, sampleCount, and totalEstablished are diagnostics, not display
// data. lastErr is non-empty if the most recent tick's ReadSMBSockets call
// failed outright (e.g. ss missing from PATH). Otherwise, read
// totalEstablished and sampleCount together: totalEstablished == 0 means
// ss itself found no established TCP sockets at all (something more
// fundamental than SMB is wrong -- e.g. ss's output format wasn't what
// this parser expects); totalEstablished > 0 but sampleCount == 0 means ss
// works but nothing is matching the 445/139 port check; sampleCount > 0
// with a history that stays at zero points at ss running and finding the
// SMB connections but not reporting their byte counters (commonly a
// privilege restriction on another process's socket info).
func (t *TrafficSampler) Snapshot(minutes int) (now TrafficPoint, peakBps float64, history []TrafficPoint, lastErr string, sampleCount, totalEstablished int) {
	t.mu.Lock()
	defer t.mu.Unlock()

	for _, p := range t.history {
		if total := p.RxBps + p.TxBps; total > peakBps {
			peakBps = total
		}
	}
	if len(t.history) > 0 {
		now = t.history[len(t.history)-1]
	}

	n := len(t.history)
	if minutes > 0 {
		if want := int(time.Duration(minutes) * time.Minute / t.tickInterval); want < n {
			n = want
		}
	}
	history = make([]TrafficPoint, n)
	copy(history, t.history[len(t.history)-n:])

	return now, peakBps, history, t.lastErr, t.lastSampleCount, t.lastTotalEstablished
}

// Run drives Tick on the sampler's own tick interval until ctx is
// cancelled. Call it once in its own goroutine for the lifetime of the
// server.
func (t *TrafficSampler) Run(ctx context.Context) {
	t.Tick(ctx) // seed a first (zero) point immediately rather than waiting a full interval
	ticker := time.NewTicker(t.tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			t.Tick(ctx)
		}
	}
}
