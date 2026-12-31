package httpserver

import (
	"encoding/json"
	"net/http"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeJSONError writes the API's stable error envelope directly, without
// needing an i18n bundle. Used for failures (e.g. a panic) where we cannot
// safely assume request-scoped services are available.
func writeJSONError(w http.ResponseWriter, status int, code, message, requestID string) {
	writeJSON(w, status, map[string]string{"code": code, "message": message, "request_id": requestID})
}

// apiError is the stable, localized error shape documented in
// docs/API.md: a machine-readable code business logic can branch on, plus
// a human-readable message that may be translated.
func (s *Server) apiError(w http.ResponseWriter, r *http.Request, status int, code string, args map[string]string) {
	locale := s.resolveLocale(r)
	message := s.i18n.T(locale, "errors."+code, args)
	writeJSONError(w, status, code, message, requestIDFrom(r.Context()))
}

// handleAPINotFound answers any /api/ request no registered route matched.
func (s *Server) handleAPINotFound(w http.ResponseWriter, r *http.Request) {
	s.apiError(w, r, http.StatusNotFound, "not_found", nil)
}

// langCookie holds the language picked in this browser, themeCookie the theme
// (frontend/src/prefs.js).
const (
	langCookie  = "sambly_lang"
	themeCookie = "sambly_theme"
)

// resolveLocale picks the language of a request the way the interface does,
// so that both always speak the same one: ?locale=, then the one picked in
// this browser, then the site's default.
func (s *Server) resolveLocale(r *http.Request) string {
	if q := r.URL.Query().Get("locale"); q != "" {
		return s.i18n.Resolve(q)
	}
	if c, err := r.Cookie(langCookie); err == nil && s.i18n.IsSupported(c.Value) {
		return c.Value
	}
	return s.i18n.Resolve(s.siteDefault(r.Context(), "default_locale"))
}
