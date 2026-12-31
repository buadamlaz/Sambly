package httpserver

import (
	"context"
	"encoding/json"
	"maps"
	"time"

	"github.com/buadamlaz/sambly/internal/samba"
)

// restartPendingKey holds, in the settings table, the smb.conf changes a
// daemon hasn't picked up yet because it reads them only when it starts. It
// is not a setting: handleGetSettings lists known keys only.
const restartPendingKey = "restart_pending"

type pendingRestart struct {
	Since   time.Time         `json:"since"`
	Running map[string]string `json:"running"` // the values the daemon started with
}

func (s *Server) loadPending(ctx context.Context) map[string]pendingRestart {
	out := map[string]pendingRestart{}
	stored, err := s.settings.All(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "loading pending restarts", "error", err)
		return out
	}
	if v := stored[restartPendingKey]; v != "" {
		if err := json.Unmarshal([]byte(v), &out); err != nil {
			return map[string]pendingRestart{}
		}
	}
	return out
}

// stillPending reports whether the daemon is running and older than the
// change. One restarted outside Sambly counts as restarted.
func stillPending(name samba.ServiceName, p pendingRestart) bool {
	started, ok := samba.StartedAt(name)
	return ok && started.Before(p.Since)
}

// noteConfChange records which daemons need a restart after smb.conf went
// from before to after. A change that is taken back is forgotten again. The
// caller holds shareConfMu.
func (s *Server) noteConfChange(ctx context.Context, before, after string) {
	ctx = context.WithoutCancel(ctx)
	pending, changed := s.loadPending(ctx), false
	for _, name := range monitoredServices {
		was, now := samba.StartupSettings(name, before), samba.StartupSettings(name, after)
		if maps.Equal(was, now) {
			continue
		}
		p, ok := pending[string(name)]
		if !ok || !stillPending(name, p) {
			p = pendingRestart{Running: was}
		}
		p.Since = time.Now()
		if maps.Equal(p.Running, now) {
			delete(pending, string(name))
		} else {
			pending[string(name)] = p
		}
		changed = true
	}
	if !changed {
		return
	}
	raw, err := json.Marshal(pending)
	if err == nil {
		err = s.settings.Set(ctx, restartPendingKey, string(raw))
	}
	if err != nil {
		s.logger.ErrorContext(ctx, "saving pending restarts", "error", err)
	}
}

// restartNeeded lists the daemons still running with older settings.
func (s *Server) restartNeeded(ctx context.Context) []string {
	pending, out := s.loadPending(ctx), []string{}
	for _, name := range monitoredServices {
		if p, ok := pending[string(name)]; ok && stillPending(name, p) {
			out = append(out, string(name))
		}
	}
	return out
}
