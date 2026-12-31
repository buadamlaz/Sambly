package httpserver

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/auth"
	"github.com/buadamlaz/sambly/internal/store"
)

// dummyHash is verified against when the submitted username does not
// exist, so a login attempt for an unknown account takes roughly the same
// time as one for a real account with a wrong password — this avoids
// leaking account existence through a timing side channel.
var dummyHash string

func init() {
	h, err := auth.HashPassword("sambly-timing-safety-placeholder")
	if err != nil {
		panic("httpserver: failed to precompute dummy password hash: " + err.Error())
	}
	dummyHash = h
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	// Remember keeps the cookie after the browser is closed.
	Remember bool `json:"remember"`
}

// maxCredentialLen bounds what an anonymous request can make this server
// hash, store in login_attempts and write to the audit log.
const maxCredentialLen = 256

// rateLimited answers an attempt the limiter refused. The refusal itself is
// audited once a minute per address: a flood must not fill the log.
func (s *Server) rateLimited(w http.ResponseWriter, r *http.Request, action, username, ip string, retryAfter time.Duration) {
	ctx := r.Context()
	now := time.Now()
	s.lockoutLogMu.Lock()
	for k, t := range s.lockoutLogged {
		if now.Sub(t) > time.Minute {
			delete(s.lockoutLogged, k)
		}
	}
	_, recently := s.lockoutLogged[ip]
	if !recently {
		s.lockoutLogged[ip] = now
	}
	s.lockoutLogMu.Unlock()
	if !recently {
		s.audit.Log(ctx, audit.Entry{Actor: "system", Action: action, Target: username,
			Result: audit.ResultDenied, IP: ip, RequestID: requestIDFrom(ctx), Detail: "locked out after too many attempts"})
	}
	minutes := strconv.Itoa(int(math.Ceil(retryAfter.Minutes())))
	s.apiError(w, r, http.StatusTooManyRequests, "rate_limited", map[string]string{"minutes": minutes})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Username == "" || req.Password == "" ||
		len(req.Username) > maxCredentialLen || len(req.Password) > maxCredentialLen {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	attempt, locked, retryAfter, err := s.limiter.Begin(ctx, req.Username, ip)
	if err != nil {
		s.logger.ErrorContext(ctx, "login: checking rate limit", "error", err)
		// Without room for the count of attempts nobody gets in.
		if msg := err.Error(); strings.Contains(msg, "disk is full") || strings.Contains(msg, "disk I/O error") {
			s.apiError(w, r, http.StatusInsufficientStorage, "disk_full", nil)
			return
		}
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if locked {
		s.rateLimited(w, r, "auth.login.failed", req.Username, ip, retryAfter)
		return
	}

	user, err := s.users.GetByUsername(ctx, req.Username)
	if err == store.ErrNotFound {
		_, _ = auth.VerifyPassword(dummyHash, req.Password)
		s.recordFailure(ctx, req.Username, ip, "no such account")
		s.apiError(w, r, http.StatusUnauthorized, "invalid_credentials", nil)
		return
	}
	if err != nil {
		s.logger.ErrorContext(ctx, "login: loading user", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}

	verify := auth.VerifyPassword
	if s.limiter.Known(ctx, req.Username, ip) {
		verify = auth.VerifyKnown
	}
	ok, err := verify(user.PasswordHash, req.Password)
	if err != nil {
		s.logger.ErrorContext(ctx, "login: verifying password", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if !ok {
		s.recordFailure(ctx, req.Username, ip, "bad password")
		s.apiError(w, r, http.StatusUnauthorized, "invalid_credentials", nil)
		return
	}
	if !user.Enabled {
		s.recordFailure(ctx, req.Username, ip, "account disabled")
		s.apiError(w, r, http.StatusForbidden, "account_disabled", nil)
		return
	}

	if err := s.limiter.Succeeded(ctx, attempt); err != nil {
		s.logger.ErrorContext(ctx, "login: recording success", "error", err)
	}

	cookieValue, sess, err := s.sessions.Create(ctx, user.ID, ip, r.UserAgent())
	if err != nil {
		s.logger.ErrorContext(ctx, "login: creating session", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	s.setSessionCookie(w, cookieValue, sess, req.Remember)

	s.audit.Log(ctx, audit.Entry{
		Actor: user.Username, Action: "auth.login.success", Target: user.Username,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"username":   user.Username,
		"role":       user.Role,
		"locale":     user.Locale,
		"csrf_token": sess.CSRFToken,
	})
}

func (s *Server) recordFailure(ctx context.Context, username, ip, detail string) {
	s.audit.Log(ctx, audit.Entry{
		Actor: "system", Action: "auth.login.failed", Target: username,
		Result: audit.ResultDenied, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := s.sessions.Destroy(r.Context(), sess.ID); err != nil {
		s.logger.ErrorContext(r.Context(), "logout: destroying session", "error", err)
	}
	s.clearSessionCookie(w)
	s.audit.Log(r.Context(), audit.Entry{
		Actor: sess.Username, Action: "auth.logout", Target: sess.Username,
		Result: audit.ResultOK, IP: clientIP(r, s.cfg.Server.TrustedProxies), RequestID: requestIDFrom(r.Context()),
	})
	writeJSON(w, http.StatusOK, map[string]bool{"signed_out": true})
}

// handleMe is the frontend's boot-time "am I logged in" check, called on
// every page load before it's known whether a session even exists yet.
// Unlike every other session-guarded route, it deliberately never 401s:
// no session at all (a first visit, a logged-out browser, an expired
// session) is the expected, common case here, not an error condition --
// the frontend already renders the login screen correctly either way, so
// answering plain 200 with an "authenticated" flag avoids the browser's
// own console logging a "failed to load resource" for something that was
// never actually a failure. This is why the route is registered without
// requireSession (see server.go) -- this handler does its own session
// lookup instead, and turns a missing/invalid session into
// {"authenticated": false} rather than a 401.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(auth.SessionCookieName)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	sess, err := s.sessions.Validate(r.Context(), cookie.Value)
	if err != nil && !sessionEnded(err) {
		s.logger.ErrorContext(r.Context(), "validating session", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "internal_error", nil)
		return
	}
	if err != nil {
		s.clearSessionCookie(w)
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":        true,
		"username":             sess.Username,
		"role":                 sess.Role,
		"locale":               sess.Locale,
		"csrf_token":           sess.CSRFToken,
		"ip":                   clientIP(r, s.cfg.Server.TrustedProxies),
		"idle_timeout_minutes": int(s.sessions.IdleTimeout().Minutes()),
		"session_expires_at":   sess.ExpiresAt.Format(time.RFC3339),
	})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// handleChangePassword lets the signed-in Sambly administrator change their
// own console password -- the application account in the users table, not
// a Samba/smbpasswd account (see docs/SECURITY.md: Application
// authentication vs. Samba accounts). The new password must meet the exact
// same rule as first-run setup's own admin account (minPasswordLength),
// deliberately kept as one shared constant rather than two separate rules.
//
// Wrong-current-password guesses share the login endpoint's own
// ratelimit.LoginLimiter (username+IP, backed by login_attempts) rather
// than going unthrottled -- found in use during a security pass: a stolen
// session cookie previously let an attacker guess the console password
// with zero rate limiting here, unlike /auth/login. Reusing the same
// limiter/table is deliberate, not just convenient: both endpoints are
// really "prove you know this account's password," so exhausting the
// budget on one correctly locks the other too.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req changePasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.CurrentPassword == "" ||
		len(req.CurrentPassword) > maxCredentialLen || len(req.NewPassword) > maxCredentialLen {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	if !validPasswordStrength(req.NewPassword) {
		s.apiError(w, r, http.StatusBadRequest, "password_too_weak", nil)
		return
	}
	if req.NewPassword == req.CurrentPassword {
		s.apiError(w, r, http.StatusBadRequest, "password_unchanged", nil)
		return
	}

	attempt, locked, retryAfter, err := s.limiter.Begin(ctx, sess.Username, ip)
	if err != nil {
		s.logger.ErrorContext(ctx, "change password: checking rate limit", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if locked {
		s.rateLimited(w, r, "account.password_changed", sess.Username, ip, retryAfter)
		return
	}

	user, err := s.users.GetByUsername(ctx, sess.Username)
	if err != nil {
		s.logger.ErrorContext(ctx, "change password: loading user", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}

	ok, err := auth.VerifyPassword(user.PasswordHash, req.CurrentPassword)
	if err != nil {
		s.logger.ErrorContext(ctx, "change password: verifying current password", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if !ok {
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "account.password_changed", Target: sess.Username,
			Result: audit.ResultDenied, IP: ip, RequestID: requestIDFrom(ctx), Detail: "wrong current password"})
		s.apiError(w, r, http.StatusUnauthorized, "current_password_incorrect", nil)
		return
	}
	if err := s.limiter.Succeeded(ctx, attempt); err != nil {
		s.logger.ErrorContext(ctx, "change password: recording successful attempt", "error", err)
	}

	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		s.logger.ErrorContext(ctx, "change password: hashing new password", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if err := s.users.UpdatePassword(ctx, user.ID, hash); err != nil {
		s.logger.ErrorContext(ctx, "change password: storing new password", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if err := s.sessions.DestroyOthers(ctx, sess.ID, user.ID); err != nil {
		s.logger.ErrorContext(ctx, "change password: ending other sessions", "error", err)
	}

	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "account.password_changed", Target: sess.Username,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx)})
	writeJSON(w, http.StatusOK, map[string]bool{"changed": true})
}
