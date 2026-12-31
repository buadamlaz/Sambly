package httpserver

import (
	"encoding/json"
	"net"
	"net/http"
	"os/user"
	"slices"
	"strings"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/samba"
)

// tailscaleRange is Tailscale's own documented CGNAT allocation
// (100.64.0.0/10) -- a real, defensible way to label a connected
// client "Tailscale" vs "LAN" from its IP alone, no extra lookup
// needed. Never parses; a bad/empty IP just isn't Tailscale.
var tailscaleRange = func() *net.IPNet {
	_, n, _ := net.ParseCIDR("100.64.0.0/10")
	return n
}()

func classifyNetwork(ip string) string {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return ""
	}
	if tailscaleRange.Contains(parsed) {
		return "tailscale"
	}
	return "lan"
}

// handleGetSessions returns one row per (session x share connection)
// join from a live `smbstatus` run -- the Sessions screen's own KPIs,
// legacy-protocol banner, and search/filter are all computed
// client-side from this list, the same pattern the Audit screen uses.
func (s *Server) handleGetSessions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, err := samba.GetSmbStatus(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "smbstatus", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	byPID := map[string]samba.SessionInfo{}
	byID := map[string]samba.SessionInfo{}
	for _, sess := range st.Sessions {
		byID[sess.ID] = sess
		// Several users can share one connection (a terminal server).
		if first, ok := byPID[sess.PID]; ok && !slices.Contains(strings.Split(first.Username, ", "), sess.Username) {
			first.Username += ", " + sess.Username
			sess = first
		}
		byPID[sess.PID] = sess
	}

	rows := make([]map[string]any, 0, len(st.Connections))
	for _, c := range st.Connections {
		// IPC$ is the administrative pipe Samba opens automatically for
		// every session (RPC, browsing, ...) -- it's a real tree
		// connection but never a share an admin configured or a user
		// picked, so it's pure noise here: confirmed live, every real
		// session has one alongside whatever share it actually opened.
		if c.Service == "IPC$" {
			continue
		}
		sess, ok := byID[c.SessionID]
		if !ok || c.SessionID == "" {
			sess = byPID[c.PID]
		}
		row := map[string]any{
			"pid":              c.PID,
			"user":             sess.Username,
			"group":            sess.Group,
			"machine":          c.Machine,
			"protocol":         sess.Protocol,
			"encryption":       sess.Encryption,
			"signing":          c.Signing,
			"share":            c.Service,
			"connected_at_raw": c.ConnectedAtRaw,
			"network":          classifyNetwork(c.Machine),
		}
		if !c.ConnectedAt.IsZero() {
			row["connected_at"] = c.ConnectedAt.UTC().Format(time.RFC3339)
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": rows})
}

// handleGetOpenFiles returns `smbstatus`'s locked-files table, with the
// numeric UID resolved to a username (best effort -- falls back to the
// raw UID string) and the filesystem SharePath resolved to a
// configured share name where one matches, since that's what the
// screen actually shows rather than a raw path.
func (s *Server) handleGetOpenFiles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st, err := samba.GetLocks(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "smbstatus", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	shareByPath := map[string]string{}
	if content, err := samba.ReadShareConfig(s.shareConfigPath(r)); err == nil {
		for _, sh := range samba.ListShares(content) {
			shareByPath[strings.TrimRight(sh.Path, "/")] = sh.Name
		}
	}

	rows := make([]map[string]any, 0, len(st.Locks))
	for _, l := range st.Locks {
		username := l.UID
		if u, err := user.LookupId(l.UID); err == nil {
			username = u.Username
		}
		share := shareByPath[strings.TrimRight(l.SharePath, "/")]
		if share == "" {
			share = l.SharePath
		}
		row := map[string]any{
			"pid":           l.PID,
			"user":          username,
			"share":         share,
			"share_path":    l.SharePath,
			"name":          l.Name,
			"deny_mode":     l.DenyMode,
			"access":        l.Access,
			"rw":            l.RW,
			"oplock":        l.Oplock,
			"opened_at_raw": l.OpenedRaw,
		}
		if !l.OpenedAt.IsZero() {
			row["opened_at"] = l.OpenedAt.UTC().Format(time.RFC3339)
		}
		rows = append(rows, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": rows})
}

type closeShareRequest struct {
	PID     string `json:"pid"`
	Service string `json:"service"`
}

// closeShare is the shared implementation behind both the Sessions
// screen's "Disconnect" and the Open Files screen's "Force-close
// handle" -- both are, in reality, the same smbcontrol primitive
// (there is no way to release a single file handle without closing
// the whole share connection that holds it), differing only in the
// audit action name so the two screens' actions stay distinguishable
// in the Audit log.
func (s *Server) closeShare(w http.ResponseWriter, r *http.Request, auditAction string) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req closeShareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	target := req.Service + " (pid " + req.PID + ")"
	// smbcontrol doesn't say whether there was anything to close.
	status, err := samba.GetSmbStatus(ctx)
	if err == nil && !slices.ContainsFunc(status.Connections, func(c samba.ShareConnection) bool {
		return c.PID == req.PID && strings.EqualFold(c.Service, req.Service)
	}) {
		s.apiError(w, r, http.StatusNotFound, "connection_gone", nil)
		return
	}
	err = samba.CloseShare(ctx, req.PID, req.Service)
	if err != nil {
		result := audit.ResultError
		if _, ok := err.(*samba.InvalidInputError); ok {
			s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
			return
		}
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: auditAction, Target: target,
			Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: auditAction, Target: target,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx)})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDisconnectSession(w http.ResponseWriter, r *http.Request) {
	s.closeShare(w, r, "session.disconnected")
}

func (s *Server) handleCloseOpenFile(w http.ResponseWriter, r *http.Request) {
	s.closeShare(w, r, "file.handle_closed")
}
