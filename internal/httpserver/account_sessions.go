package httpserver

import (
	"net/http"
	"strings"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/auth"
)

const maxUserAgentShown = 300

// handleListAccountSessions lists the browsers signed in to Sambly with the
// caller's account (not SMB sessions, see handleGetSessions).
func (s *Server) handleListAccountSessions(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	open, err := s.sessions.List(r.Context(), sess.UserID)
	if err != nil {
		s.logger.ErrorContext(r.Context(), "listing console sessions", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	out := make([]map[string]any, 0, len(open))
	for _, o := range open {
		agent := o.UserAgent
		if len(agent) > maxUserAgentShown {
			agent = strings.ToValidUTF8(agent[:maxUserAgentShown], "")
		}
		out = append(out, map[string]any{
			"id": o.ID, "current": o.ID == sess.ID, "ip": o.IP, "user_agent": agent,
			"created_at": o.CreatedAt.Format(time.RFC3339), "last_seen_at": o.LastSeen.Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

// handleCloseAccountSessions ends one ({id}) or all of the caller's other
// sessions, never the one that asks.
func (s *Server) handleCloseAccountSessions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	id := r.PathValue("id")
	open, err := s.sessions.List(ctx, sess.UserID)
	var closing []auth.SessionInfo
	for _, o := range open {
		if o.ID != sess.ID && (id == "" || o.ID == id) {
			closing = append(closing, o)
		}
	}
	if err == nil && id != "" && len(closing) == 0 {
		s.apiError(w, r, http.StatusNotFound, "not_found", nil)
		return
	}
	target := "all others"
	if err == nil && id != "" {
		target = closing[0].IP
		err = s.sessions.Destroy(ctx, id)
	} else if err == nil {
		err = s.sessions.DestroyOthers(ctx, sess.ID, sess.UserID)
	}
	entry := audit.Entry{Actor: sess.Username, Action: "auth.session_closed", Target: target, Result: audit.ResultOK,
		IP: clientIP(r, s.cfg.Server.TrustedProxies), RequestID: requestIDFrom(ctx)}
	if err != nil {
		s.logger.ErrorContext(ctx, "closing console sessions", "error", err)
		entry.Result, entry.Detail = audit.ResultError, err.Error()
		s.audit.Log(ctx, entry)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	s.audit.Log(ctx, entry)
	writeJSON(w, http.StatusOK, map[string]int{"closed": len(closing)})
}
