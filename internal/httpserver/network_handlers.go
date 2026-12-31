package httpserver

import (
	"net/http"
	"strconv"
	"time"
)

// maxNetworkMinutes is the sampler's own retention (see
// cmd/sambly/main.go's NewTrafficSampler call) -- the API refuses to
// promise more history than actually exists.
const maxNetworkMinutes = 60

// handleGetNetworkTraffic serves live SMB throughput: the current rate,
// the peak observed across the full retained window (always, regardless
// of how much history is returned -- see TrafficSampler.Snapshot), and up
// to `minutes` of history for a sparkline (default and max: 60 -- the
// sampler's own retention). The Dashboard's Network card asks for a short
// slice (e.g. minutes=10); a future Monitoring screen's own time-range
// picker can ask for more, up to the full hour, from this same endpoint.
// The sampler runs continuously in the background (see
// cmd/sambly/main.go), independent of how often this is polled.
func (s *Server) handleGetNetworkTraffic(w http.ResponseWriter, r *http.Request) {
	minutes := maxNetworkMinutes
	if v := r.URL.Query().Get("minutes"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= maxNetworkMinutes {
			minutes = n
		}
	}

	now, peakBps, history, lastErr, sampleCount, totalEstablished := s.traffic.Snapshot(minutes)

	points := make([]map[string]any, len(history))
	for i, p := range history {
		points[i] = map[string]any{
			"at":     p.At.Format(time.RFC3339),
			"rx_bps": p.RxBps,
			"tx_bps": p.TxBps,
		}
	}

	resp := map[string]any{
		"now_rx_bps":        now.RxBps,
		"now_tx_bps":        now.TxBps,
		"peak_bps":          peakBps,
		"history":           points,
		"sample_count":      sampleCount,
		"total_established": totalEstablished,
	}
	// Diagnostic only, omitted entirely on a healthy sampler -- see
	// TrafficSampler.Snapshot's doc comment for how to read this alongside
	// sample_count.
	if lastErr != "" {
		resp["sampler_error"] = lastErr
	}
	writeJSON(w, http.StatusOK, resp)
}
