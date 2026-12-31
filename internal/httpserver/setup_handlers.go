package httpserver

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/auth"
	"github.com/buadamlaz/sambly/internal/store"
)

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := s.users.Count(r.Context())
	if err != nil {
		s.logger.ErrorContext(r.Context(), "setup status: counting users", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"setup_complete": n > 0, "code_required": n == 0 && setupCodeNeeded(r)})
}

// sameOrigin is false only if the browser says the request comes from
// another site.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin":
		return true
	case "cross-site", "same-site":
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	// A reverse proxy may rewrite the port in Host, so names are compared.
	return err == nil && u.Hostname() != "" && u.Hostname() == hostOnly(r.Host)
}

func hostOnly(host string) string {
	u, err := url.Parse("//" + host)
	if err != nil {
		return host
	}
	return u.Hostname()
}

// newSetupCode is random enough (80 bits) that guessing needs no throttle.
func newSetupCode() string {
	c := rand.Text()[:16]
	return c[:4] + "-" + c[4:8] + "-" + c[8:12] + "-" + c[12:]
}

// SetupCode is printed to the log while there is no administrator yet.
func (s *Server) SetupCode() string { return s.setupCode }

// setupCodeNeeded reports whether creating the first administrator takes the
// code from the server's log. Until then the panel belongs to whoever opens
// it first, so only a browser on the server itself may do without: a direct
// connection from loopback, addressed as localhost (which also keeps out a
// web page that rebinds its own name to 127.0.0.1), not passed on by a proxy.
func setupCodeNeeded(r *http.Request) bool {
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Real-Ip", "Forwarded", "Via"} {
		if r.Header.Get(h) != "" {
			return true
		}
	}
	remote, _, _ := net.SplitHostPort(r.RemoteAddr)
	host := hostOnly(r.Host)
	return !isLoopback(remote) || host != "localhost" && !isLoopback(host)
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type setupAdminRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Locale   string `json:"locale"`
	Code     string `json:"code"`
}

// handleSetupAdmin creates Sambly's first administrator account. It is
// only reachable while zero users exist: once setup completes there is no
// standing "create the first admin" endpoint left exposed (docs/SECURITY.md).
func (s *Server) handleSetupAdmin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	n, err := s.users.Count(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "setup admin: counting users", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if n > 0 {
		s.apiError(w, r, http.StatusConflict, "setup_already_complete", nil)
		return
	}

	// There is no session yet, hence no CSRF token. Another website open in
	// the same browser can still post here, but not as JSON and not without
	// the browser naming it as the origin.
	if ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || ct != "application/json" || !sameOrigin(r) {
		s.apiError(w, r, http.StatusForbidden, "cross_origin", nil)
		return
	}

	var req setupAdminRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	if setupCodeNeeded(r) && subtle.ConstantTimeCompare([]byte(strings.ToUpper(strings.TrimSpace(req.Code))), []byte(s.setupCode)) != 1 {
		s.audit.Log(ctx, audit.Entry{Actor: "system", Action: "setup.refused", Target: "setup",
			Result: audit.ResultDenied, IP: ip, RequestID: requestIDFrom(ctx)})
		s.apiError(w, r, http.StatusForbidden, "setup_code_invalid", nil)
		return
	}
	if !validUsername(req.Username) {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	if len(req.Password) > maxCredentialLen {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	if !validPasswordStrength(req.Password) {
		s.apiError(w, r, http.StatusBadRequest, "password_too_weak", nil)
		return
	}
	locale := s.i18n.Resolve(req.Locale)

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.logger.ErrorContext(ctx, "setup admin: hashing password", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}

	user, err := s.users.CreateFirst(ctx, req.Username, hash, "admin", locale)
	if err != nil {
		if err == store.ErrAlreadyExists {
			s.apiError(w, r, http.StatusConflict, "setup_already_complete", nil)
			return
		}
		s.logger.ErrorContext(ctx, "setup admin: creating user", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}

	// The language of the setup is the site's until somebody changes it.
	if err := s.settings.Set(ctx, "default_locale", locale); err != nil {
		s.logger.ErrorContext(ctx, "setup admin: saving the language", "error", err)
	}

	cookieValue, sess, err := s.sessions.Create(ctx, user.ID, ip, r.UserAgent())
	if err != nil {
		s.logger.ErrorContext(ctx, "setup admin: creating session", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	s.setSessionCookie(w, cookieValue, sess, false)

	s.audit.Log(ctx, audit.Entry{
		Actor: user.Username, Action: "setup.completed", Target: user.Username,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx),
	})

	writeJSON(w, http.StatusCreated, map[string]any{
		"username":   user.Username,
		"role":       user.Role,
		"locale":     user.Locale,
		"csrf_token": sess.CSRFToken,
	})
}

func (s *Server) handleI18nBundle(w http.ResponseWriter, r *http.Request) {
	locale := r.PathValue("locale")
	writeJSON(w, http.StatusOK, map[string]any{
		"locale":  s.i18n.Resolve(locale),
		"strings": s.i18n.All(locale),
	})
}
