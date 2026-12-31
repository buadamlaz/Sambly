package httpserver

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
)

// maxAuditExportRows is far higher than maxAuditRecentLimit (the Audit
// screen's own working set) on purpose: an export is meant to be the
// whole trail, not whatever page the UI happens to be showing. It still
// caps the query rather than leaving it unbounded.
const maxAuditExportRows = 50000

// csvText keeps a spreadsheet from running a value as a formula: file and
// login names in the log are chosen by others.
func csvText(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// handleAuditExport streams the audit trail as CSV, honoring the same
// category/q filter the Audit screen's own table and pager use -- the
// design's own export flow reports the filtered row count in its toast
// (matched, not the whole table), so exporting while a filter is active
// is meant to export that filtered view, not silently the entire trail.
// Read-only, but exporting is itself worth a record of who did it.
func (s *Server) handleAuditExport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()

	category := q.Get("category")
	if category == "" {
		category = "all"
	}
	if !validAuditCategories[category] {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	filter := audit.Filter{Category: category, Query: q.Get("q")}

	records, err := s.audit.Paginated(ctx, filter, 0, maxAuditExportRows)
	if err != nil {
		s.logger.ErrorContext(ctx, "audit export: querying", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}

	sess := sessionFrom(ctx)
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "audit.exported", Target: "audit_log",
		Result: audit.ResultOK, IP: clientIP(r, s.cfg.Server.TrustedProxies), RequestID: requestIDFrom(ctx),
		Detail: "rows=" + strconv.Itoa(len(records)) + " category=" + category})

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="sambly-audit.csv"`)

	cw := csv.NewWriter(longDownload(w))
	cw.Write([]string{"timestamp", "actor", "action", "target", "result", "ip", "detail"})
	for _, rec := range records {
		cw.Write([]string{
			rec.Timestamp.Format(time.RFC3339),
			csvText(rec.Actor),
			rec.Action,
			csvText(rec.Target),
			string(rec.Result),
			rec.IP,
			csvText(rec.Detail),
		})
	}
	cw.Flush()
}
