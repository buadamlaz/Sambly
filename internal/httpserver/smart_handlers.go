package httpserver

import (
	"net/http"
	"time"

	"github.com/buadamlaz/sambly/internal/samba"
)

// handleGetSMART serves the sampler's most recently completed scan (see
// internal/samba.SMARTSampler) -- never runs smartctl synchronously
// against a request, since probing a spun-down disk can take real
// seconds. "loading" is only ever true before the very first scan
// finishes (a fresh process start); after that this always answers
// immediately from cache, even while a new scan is in flight in the
// background.
func (s *Server) handleGetSMART(w http.ResponseWriter, r *http.Request) {
	devices, installed, loading, scannedAt := s.smart.Snapshot()
	if devices == nil {
		devices = []samba.SMARTDevice{}
	}

	resp := map[string]any{
		"available": installed && !loading,
		"loading":   loading,
		"devices":   devices,
	}
	if !installed {
		resp["reason"] = "smartctl_not_installed"
	}
	if !scannedAt.IsZero() {
		resp["scanned_at"] = scannedAt.Format(time.RFC3339)
	}

	writeJSON(w, http.StatusOK, resp)
}
