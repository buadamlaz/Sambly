package httpserver

import (
	"errors"
	"net/http"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/samba"
	"github.com/buadamlaz/sambly/internal/sysinfo"
)

// monitoredServices is what the dashboard's service-health card shows.
// winbind is deliberately excluded: Sambly is made for a standalone
// server without Active Directory/domain membership. The
// samba.Winbind service name itself stays defined and controllable
// (Status/Control both still accept it) so domain support can be added
// later without touching this list's shape -- see docs/SECURITY.md.
var monitoredServices = []samba.ServiceName{samba.Smbd, samba.Nmbd}

func (s *Server) handleSambaStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	info := samba.Detect(ctx, s.cfg.Samba.ConfigPath)

	services := make(map[string]string, len(monitoredServices))
	enabled := make(map[string]bool, len(monitoredServices))
	for _, name := range monitoredServices {
		state, err := samba.Status(ctx, name)
		if err != nil {
			s.logger.ErrorContext(ctx, "samba status: checking service", "service", name, "error", err)
			state = samba.StateError
		}
		services[string(name)] = string(state)

		isEnabled, err := samba.IsEnabled(ctx, name)
		if err != nil {
			s.logger.ErrorContext(ctx, "samba status: checking autostart", "service", name, "error", err)
		}
		enabled[string(name)] = isEnabled
	}

	facts := sysinfo.Collect()
	auditAll, netbios, globalVFS := false, true, []string{}
	if content, err := samba.ReadShareConfig(s.shareConfigPath(r)); err == nil {
		auditAll, netbios, globalVFS = samba.FileAuditAll(content), samba.NetBIOSOn(content), samba.GlobalVFS(content)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"installed":      info.Installed,
		"version":        info.Version,
		"config_path":    info.ConfigPath,
		"sambly_version": s.Version,
		"allowed_dirs":   s.cfg.Filesystem.AllowedDirs,
		"services":       services,
		"enabled":        enabled,
		// Daemons running with smb.conf values that have changed since
		// they started, and whether [global] audits every share.
		"restart_needed": s.restartNeeded(ctx),
		"file_audit_all": auditAll,
		// Off: nmbd is meant to be stopped.
		"netbios": netbios,
		// Modules a share inherits as long as it has no list of its own.
		"vfs_global": nonNilStrings(globalVFS),
		"server": map[string]any{
			"hostname":       facts.Hostname,
			"os":             facts.OS,
			"kernel":         facts.Kernel,
			"uptime_seconds": int64(facts.Uptime.Seconds()),
		},
	})
}

var serviceActionAudit = map[samba.ServiceAction]string{
	samba.Start:   "service.started",
	samba.Stop:    "service.stopped",
	samba.Restart: "service.restarted",
	samba.Reload:  "service.reloaded",
	samba.Enable:  "service.enabled",
	samba.Disable: "service.disabled",
}

func (s *Server) handleSambaServiceControl(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := samba.ServiceName(r.PathValue("name"))
	action := samba.ServiceAction(r.PathValue("action"))
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	if !name.Valid() || !action.Valid() {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	err := samba.Control(ctx, name, action)
	if err == nil && (action == samba.Start || action == samba.Restart) {
		err = samba.CheckStarted(ctx, name, s.shareConfigPath(r))
	}

	result := audit.ResultOK
	detail := ""
	if err != nil {
		result = audit.ResultError
		detail = err.Error()
	}
	s.audit.Log(ctx, audit.Entry{
		Actor: sess.Username, Action: serviceActionAudit[action], Target: string(name),
		Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail,
	})

	if err != nil {
		s.logger.ErrorContext(ctx, "samba service control failed", "service", name, "action", action, "error", err)
		switch {
		case errors.Is(err, samba.ErrByHand):
			s.apiError(w, r, http.StatusConflict, "smbd_by_hand", nil)
			return
		case errors.Is(err, samba.ErrNetBIOSOff):
			s.apiError(w, r, http.StatusConflict, "netbios_disabled", nil)
			return
		case errors.Is(err, samba.ErrDidNotStay):
			s.apiError(w, r, http.StatusConflict, "service_did_not_start", map[string]string{"service": string(name)})
			return
		}
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	state, err := samba.Status(ctx, name)
	if err != nil {
		state = samba.StateError
	}
	isEnabled, err := samba.IsEnabled(ctx, name)
	if err != nil {
		isEnabled = false
	}
	writeJSON(w, http.StatusOK, map[string]any{"service": string(name), "state": string(state), "enabled": isEnabled})
}

func (s *Server) handleSambaTestparm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	info := samba.Detect(ctx, s.cfg.Samba.ConfigPath)

	result, err := samba.Testparm(ctx, info.ConfigPath)
	if err != nil {
		s.logger.ErrorContext(ctx, "testparm failed", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       result.OK,
		"warnings": nonNilStrings(result.Warnings),
		"errors":   nonNilStrings(result.Errors),
	})
}
