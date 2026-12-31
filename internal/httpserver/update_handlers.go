package httpserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/update"
)

// updateError names err for the interface ("settings.update_error_...").
func updateError(err error) string {
	for _, e := range []struct {
		err  error
		code string
	}{
		{update.ErrUnreachable, "unreachable"}, {update.ErrSignature, "signature"}, {update.ErrManifest, "signature"},
		{update.ErrChecksum, "checksum"}, {update.ErrPlatform, "platform"}, {update.ErrTrial, "trial"},
	} {
		if errors.Is(err, e.err) {
			return e.code
		}
	}
	if err != nil {
		return "failed"
	}
	return ""
}

func (s *Server) updateStatus() map[string]any {
	st := update.Status{Unsupported: "dev"}
	if s.Updates != nil {
		st = s.Updates.Status()
	}
	out := map[string]any{
		"version": s.Version, "unsupported": st.Unsupported, "latest": st.Latest, "available": st.Available,
		"notes_url": st.NotesURL, "checked_at": nil, "check_error": updateError(st.CheckErr),
		"installing": st.Installing, "install_error": updateError(st.InstallErr), "last": nil,
	}
	if !st.CheckedAt.IsZero() {
		out["checked_at"] = st.CheckedAt.UTC().Format(time.RFC3339)
	}
	if st.Last != nil {
		out["last"] = map[string]any{"from": st.Last.From, "to": st.Last.To, "ok": st.Last.OK}
	}
	return out
}

func (s *Server) handleGetUpdate(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.updateStatus())
}

// handleCheckUpdate asks now. That it failed is part of the answer.
func (s *Server) handleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	if s.Updates != nil {
		allowLongRun(w)
		if err := s.Updates.Check(r.Context()); err != nil && !errors.Is(err, update.ErrUnsupported) {
			s.logger.WarnContext(r.Context(), "checking for an update", "error", err)
		}
	}
	writeJSON(w, http.StatusOK, s.updateStatus())
}

func (s *Server) handleInstallUpdate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)
	var req struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !update.ValidVersion(req.Version) {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	err := update.ErrUnsupported
	if s.Updates != nil {
		err = s.Updates.Install(req.Version, sess.Username, ip)
	}
	if err != nil {
		s.apiError(w, r, http.StatusConflict, "update_not_possible", nil)
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "update.started", Target: "v" + req.Version,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx)})
	writeJSON(w, http.StatusAccepted, s.updateStatus())
}
