package samba

import (
	"context"
	"testing"
	"time"
)

func TestTrafficSamplerSnapshotWindowing(t *testing.T) {
	// A 10s tick with 100s retention keeps 10 points; minutes=1 (60s) then
	// asks for the last 6 of them (60s / 10s tick = 6 points).
	s := NewTrafficSampler(nil, 10*time.Second, 100*time.Second)
	if s.maxHistory != 10 {
		t.Fatalf("expected maxHistory=10, got %d", s.maxHistory)
	}
	base := time.Now()
	for i := 0; i < 10; i++ {
		s.history = append(s.history, TrafficPoint{At: base.Add(time.Duration(i) * 10 * time.Second), RxBps: float64(i)})
	}
	// The peak (index 2) sits outside the last-6 slice a minutes=1 request
	// would return -- Snapshot must still find it, since peak_bps always
	// reflects the full retained window, not just the returned slice.
	s.history[2].RxBps = 999

	now, peak, hist, lastErr, sampleCount, totalEstablished := s.Snapshot(1)
	if len(hist) != 6 {
		t.Fatalf("expected a 6-point slice for minutes=1 at a 10s tick, got %d", len(hist))
	}
	if peak != 999 {
		t.Fatalf("expected peak to reflect the full retained history (999), got %v", peak)
	}
	if now.RxBps != 9 {
		t.Fatalf("expected 'now' to be the most recent point (RxBps=9), got %v", now.RxBps)
	}
	if lastErr != "" || sampleCount != 0 || totalEstablished != 0 {
		t.Errorf("expected zero-value diagnostics with no Tick ever called, got err=%q sampleCount=%d totalEstablished=%d",
			lastErr, sampleCount, totalEstablished)
	}
}

func TestTrafficSamplerSnapshotNonPositiveMinutesReturnsEverything(t *testing.T) {
	s := NewTrafficSampler(nil, time.Second, 5*time.Second)
	for i := 0; i < 5; i++ {
		s.history = append(s.history, TrafficPoint{RxBps: float64(i)})
	}
	_, _, hist, _, _, _ := s.Snapshot(0)
	if len(hist) != 5 {
		t.Fatalf("expected minutes<=0 to return everything retained (5), got %d", len(hist))
	}
}

func TestTrafficSamplerTickTrimsToMaxHistory(t *testing.T) {
	s := NewTrafficSampler(nil, time.Millisecond, 3*time.Millisecond) // maxHistory = 3
	ctx := context.Background()
	for i := 0; i < 10; i++ {
		s.Tick(ctx) // trims on every call regardless of whether ss is even installed
	}
	if len(s.history) != 3 {
		t.Fatalf("expected history capped at maxHistory=3 after 10 ticks, got %d", len(s.history))
	}
}
