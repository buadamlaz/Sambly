package httpserver

import (
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/samba"
)

// maxLogEntriesReturned bounds a single response regardless of how much
// of the file matched -- this is a viewer, not a bulk export (Download
// exists for the full file).
const maxLogEntriesReturned = 500

// logPath resolves the log file of the daemon named by ?service= (smbd
// unless it says nmbd) from the running smb.conf -- never a client-supplied
// path.
func (s *Server) logPath(r *http.Request) (samba.ServiceName, string, bool) {
	name := samba.ServiceName(r.URL.Query().Get("service"))
	if name == "" {
		name = samba.Smbd
	}
	if name != samba.Smbd && name != samba.Nmbd {
		return "", "", false
	}
	content, err := samba.ReadShareConfig(s.shareConfigPath(r))
	if err != nil {
		content = "" // Samba's default path
	}
	return name, samba.ResolveLogPath(name, samba.GlobalDirectives(content)), true
}

// handleGetSambaLogs serves a filtered, searched view of smbd's or nmbd's own
// log file for the Logs screen. Read-only, no audit entry (matches
// GET /api/v1/samba/sessions and /openfiles).
func (s *Server) handleGetSambaLogs(w http.ResponseWriter, r *http.Request) {
	name, path, ok := s.logPath(r)
	if !ok {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	entries, size, err := samba.ReadLog(path)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{
				"path": path, "size_bytes": 0, "total": 0,
				"counts": map[string]int{"all": 0, "error": 0, "warn": 0, "info": 0, "auth": 0},
				"lines":  []any{},
			})
			return
		}
		s.logger.ErrorContext(r.Context(), "reading samba log", "service", name, "path", path, "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	counts := map[string]int{"all": len(entries), "error": 0, "warn": 0, "info": 0, "auth": 0}
	for _, e := range entries {
		counts[e.Bucket]++
	}

	level := r.URL.Query().Get("level")
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("query")))
	limit := maxLogEntriesReturned
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= maxLogEntriesReturned {
			limit = n
		}
	}

	// Newest first, matching the design's live-tail convention, and
	// bounded to limit as soon as it's reached rather than filtering the
	// whole file first.
	lines := make([]map[string]any, 0, limit)
	for i := len(entries) - 1; i >= 0 && len(lines) < limit; i-- {
		e := entries[i]
		if level != "" && level != "all" && e.Bucket != level {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(e.Message), query) && !strings.Contains(strings.ToLower(e.Service), query) {
			continue
		}
		ts := e.TimeRaw
		if !e.Time.IsZero() {
			ts = e.Time.Format("2006-01-02 15:04:05")
		}
		lines = append(lines, map[string]any{
			"ts": ts, "lvl": e.Bucket, "level_num": e.Level, "svc": e.Service, "func": e.Func, "msg": e.Message,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"path":       path,
		"size_bytes": size,
		"total":      len(entries),
		"counts":     counts,
		"lines":      lines,
	})
}

// handleGetFileOps serves the file operations shares were told to record
// (Settings > Logging & audit, or a share's own auditing) for the Logs
// screen's second tab.
func (s *Server) handleGetFileOps(w http.ResponseWriter, r *http.Request) {
	ops, err := samba.ReadFileOps(r.Context())
	if err != nil {
		s.logger.ErrorContext(r.Context(), "reading recorded file operations", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "journal_unavailable", nil)
		return
	}
	enabled := false
	if content, err := samba.ReadShareConfig(s.shareConfigPath(r)); err == nil {
		enabled = samba.FileAuditAll(content) ||
			slices.ContainsFunc(samba.ListShares(content), func(sh samba.Share) bool { return sh.Audit })
	}
	kind := r.URL.Query().Get("op")
	counts := map[string]int{"all": len(ops), "write": 0, "rename": 0, "delete": 0, "mkdir": 0, "other": 0}
	lines := make([]map[string]any, 0, maxLogEntriesReturned)
	for _, o := range ops {
		counts[o.Op]++
		if kind != "" && kind != "all" && o.Op != kind || len(lines) == maxLogEntriesReturned {
			continue
		}
		lines = append(lines, map[string]any{
			"ts": o.Time.Format("2006-01-02 15:04:05"), "op": o.Op, "raw": o.Raw, "user": o.User, "ip": o.IP,
			"path": o.Path, "to": o.To, "count": o.Count,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"enabled": enabled, "total": len(ops), "counts": counts, "lines": lines})
}

// handleDownloadSambaLog serves the real, complete log file (not just
// the parsed/bounded view handleGetSambaLogs returns).
func (s *Server) handleDownloadSambaLog(w http.ResponseWriter, r *http.Request) {
	name, path, ok := s.logPath(r)
	if !ok {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	f, info, err := samba.OpenLog(path)
	if err != nil {
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	defer f.Close()

	ctx := r.Context()
	sess := sessionFrom(ctx)
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "logs.downloaded", Target: path,
		Result: audit.ResultOK, IP: clientIP(r, s.cfg.Server.TrustedProxies), RequestID: requestIDFrom(ctx)})

	// A live log file changes constantly and the download filename itself
	// changed once already -- no-store keeps the browser from ever
	// reusing a stale cached response (http.ServeContent would otherwise
	// enable conditional-GET/Last-Modified caching here).
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="`+string(name)+`.log"`)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	io.CopyN(longDownload(w), f, info.Size()) // it may be growing
}
