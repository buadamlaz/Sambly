package httpserver

import (
	"net/http"
	"strconv"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
)

const (
	defaultAuditRecentLimit = 4
	// maxAuditRecentLimit bounds a single page -- the Dashboard's small
	// widget uses a tiny limit, the Audit screen's own pager offers
	// 50/100/200 rows per page (all server-side filter/search/paging,
	// never an unbounded working set in one call).
	maxAuditRecentLimit = 200
)

var validAuditCategories = map[string]bool{"all": true, "security": true, "config": true, "files": true, "denied": true}

func (s *Server) handleAuditRecent(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := r.Context()

	limit := defaultAuditRecentLimit
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= maxAuditRecentLimit {
			limit = n
		}
	}

	category := q.Get("category")
	if category == "" {
		category = "all"
	}
	if !validAuditCategories[category] {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	offset := 0
	if raw := q.Get("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
			return
		}
		offset = n
	}

	filter := audit.Filter{Category: category, Query: q.Get("q")}
	records, err := s.audit.Paginated(ctx, filter, offset, limit)
	if err != nil {
		s.logger.ErrorContext(ctx, "audit recent: querying", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	matched, err := s.audit.Count(ctx, filter)
	if err != nil {
		s.logger.ErrorContext(ctx, "audit recent: counting matches", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	counts, err := s.audit.CategoryCounts(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "audit recent: counting categories", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}

	entries := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		entries = append(entries, map[string]any{
			"id":        rec.ID,
			"timestamp": rec.Timestamp.Format(time.RFC3339),
			"actor":     rec.Actor,
			"action":    rec.Action,
			"target":    rec.Target,
			"result":    string(rec.Result),
			"ip":        rec.IP,
			"detail":    rec.Detail,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"entries": entries,
		"counts":  counts,
		"matched": matched,
	})
}
