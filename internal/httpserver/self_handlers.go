package httpserver

import (
	"net/http"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/config"
)

// selfStatus is about Sambly's own service: its settings file, and whether
// that has changed since the start, the only time it is read.
func (s *Server) selfStatus() map[string]any {
	out := map[string]any{"started_at": s.startedAt, "config_path": "", "changed": []string{}, "config_error": ""}
	if s.ConfigPath == "" {
		return out
	}
	out["config_path"] = s.ConfigPath
	if abs, err := filepath.Abs(s.ConfigPath); err == nil {
		out["config_path"] = abs
	}
	changed, err := config.Changed(s.cfg, s.ConfigPath)
	if err != nil {
		out["config_error"] = plainConfigError(err)
	} else if changed != nil {
		out["changed"] = changed
	}
	return out
}

var configErrorNoise = regexp.MustCompile(`^config: (parsing .*?: yaml: )?(unmarshal errors:\s*)?| in type config\.\w+`)

// plainConfigError leaves the line and what is wrong with it.
func plainConfigError(err error) string {
	return strings.Join(strings.Fields(configErrorNoise.ReplaceAllString(err.Error(), "")), " ")
}

func (s *Server) handleGetSelf(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.selfStatus())
}

// handleRestartSelf starts Sambly again with the settings file as it is now,
// but not with one it would refuse: nobody could reach the page then.
func (s *Server) handleRestartSelf(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	entry := audit.Entry{Actor: sess.Username, Action: "service.restarted", Target: "sambly", Result: audit.ResultOK,
		IP: clientIP(r, s.cfg.Server.TrustedProxies), RequestID: requestIDFrom(ctx)}
	st := s.selfStatus()
	if problem := st["config_error"].(string); problem != "" {
		entry.Result, entry.Detail = audit.ResultError, problem
		s.audit.Log(ctx, entry)
		s.apiError(w, r, http.StatusConflict, "own_config_invalid", nil)
		return
	}
	if s.Updates != nil && s.Updates.Status().Installing != "" || s.Restart == nil || !s.Restart() {
		s.apiError(w, r, http.StatusConflict, "restart_not_now", nil)
		return
	}
	entry.Detail = strings.Join(st["changed"].([]string), ", ")
	s.audit.Log(ctx, entry)
	writeJSON(w, http.StatusAccepted, st)
}
