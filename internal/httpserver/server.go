// Package httpserver wires Sambly's HTTP API and static frontend together
// behind a small stack of security middleware.
package httpserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/auth"
	"github.com/buadamlaz/sambly/internal/config"
	"github.com/buadamlaz/sambly/internal/hostmetrics"
	"github.com/buadamlaz/sambly/internal/i18n"
	"github.com/buadamlaz/sambly/internal/ratelimit"
	"github.com/buadamlaz/sambly/internal/samba"
	"github.com/buadamlaz/sambly/internal/store"
	"github.com/buadamlaz/sambly/internal/update"
)

type Server struct {
	// Version of Sambly itself, shown to signed-in users only.
	Version string
	// Updates may be nil (tests).
	Updates *update.Updater
	// ConfigPath is Sambly's own settings file.
	ConfigPath string
	// Restart starts Sambly again shortly after it returns true; false: not
	// now, an update is being tried out. May be nil (tests).
	Restart   func() bool
	startedAt string

	cfg          *config.Config
	sessions     *auth.Manager
	users        *store.UserRepo
	managedUsers *store.ManagedUserRepo
	settings     *store.SettingsRepo
	audit        *audit.Logger
	limiter      *ratelimit.LoginLimiter
	i18n         *i18n.Bundle
	web          fs.FS
	logger       *slog.Logger
	traffic      *samba.TrafficSampler
	smart        *samba.SMARTSampler
	hostMetrics  *hostmetrics.Sampler

	// shareConfMu serializes every read-modify-write against smb.conf --
	// two admins (or two tabs) saving a share at the same instant must
	// never race and corrupt the file or silently drop one edit.
	shareConfMu sync.Mutex

	// accountMu: one change to users and groups at a time. useradd and the
	// Samba database know nothing of each other.
	accountMu sync.Mutex

	setupCode string // see setupCodeNeeded

	// authRemoved holds the names whose Samba entry was deleted here: only
	// then may the Unix account go as well.
	authRemoved sync.Map

	lockoutLogMu  sync.Mutex
	lockoutLogged map[string]time.Time // address -> last audited refusal
}

func New(cfg *config.Config, sessions *auth.Manager, users *store.UserRepo, managedUsers *store.ManagedUserRepo,
	settings *store.SettingsRepo, auditLogger *audit.Logger, limiter *ratelimit.LoginLimiter, bundle *i18n.Bundle,
	web fs.FS, logger *slog.Logger, traffic *samba.TrafficSampler, smart *samba.SMARTSampler, hostMetrics *hostmetrics.Sampler) *Server {
	return &Server{
		cfg: cfg, sessions: sessions, users: users, managedUsers: managedUsers, settings: settings, audit: auditLogger,
		limiter: limiter, i18n: bundle, web: web, logger: logger, traffic: traffic, smart: smart, hostMetrics: hostMetrics,
		lockoutLogged: map[string]time.Time{}, setupCode: newSetupCode(), startedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/v1/setup/status", s.handleSetupStatus)
	mux.HandleFunc("POST /api/v1/setup/admin", s.handleSetupAdmin)
	mux.HandleFunc("GET /api/v1/i18n/{locale}", s.handleI18nBundle)
	mux.HandleFunc("GET /api/v1/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/v1/settings", s.requireSession(s.requireCSRF(s.handleUpdateSettings)))

	mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/v1/auth/logout", s.requireSession(s.requireCSRF(s.handleLogout)))
	// Deliberately not behind requireSession -- see handleMe's own comment.
	mux.HandleFunc("GET /api/v1/auth/me", s.handleMe)
	mux.HandleFunc("POST /api/v1/account/password", s.requireSession(s.requireCSRF(s.handleChangePassword)))
	mux.HandleFunc("GET /api/v1/account/sessions", s.requireSession(s.handleListAccountSessions))
	mux.HandleFunc("DELETE /api/v1/account/sessions", s.requireSession(s.requireCSRF(s.handleCloseAccountSessions)))
	mux.HandleFunc("DELETE /api/v1/account/sessions/{id}", s.requireSession(s.requireCSRF(s.handleCloseAccountSessions)))

	mux.HandleFunc("GET /api/v1/sambly", s.requireSession(s.handleGetSelf))
	mux.HandleFunc("POST /api/v1/sambly/restart", s.requireSession(s.requireCSRF(s.handleRestartSelf)))
	mux.HandleFunc("GET /api/v1/update", s.requireSession(s.handleGetUpdate))
	mux.HandleFunc("POST /api/v1/update/check", s.requireSession(s.requireCSRF(s.handleCheckUpdate)))
	mux.HandleFunc("POST /api/v1/update/install", s.requireSession(s.requireCSRF(s.handleInstallUpdate)))

	mux.HandleFunc("GET /api/v1/samba/status", s.requireSession(s.handleSambaStatus))
	mux.HandleFunc("POST /api/v1/samba/services/{name}/{action}", s.requireSession(s.requireCSRF(s.handleSambaServiceControl)))
	mux.HandleFunc("POST /api/v1/samba/testparm", s.requireSession(s.requireCSRF(s.handleSambaTestparm)))
	mux.HandleFunc("GET /api/v1/samba/global", s.requireSession(s.handleGetGlobalConfig))
	mux.HandleFunc("PUT /api/v1/samba/global", s.requireSession(s.requireCSRF(s.handleUpdateGlobalConfig)))
	mux.HandleFunc("GET /api/v1/samba/sessions", s.requireSession(s.handleGetSessions))
	mux.HandleFunc("POST /api/v1/samba/sessions/disconnect", s.requireSession(s.requireCSRF(s.handleDisconnectSession)))
	mux.HandleFunc("GET /api/v1/samba/openfiles", s.requireSession(s.handleGetOpenFiles))
	mux.HandleFunc("POST /api/v1/samba/openfiles/close", s.requireSession(s.requireCSRF(s.handleCloseOpenFile)))
	mux.HandleFunc("GET /api/v1/samba/network", s.requireSession(s.handleGetNetworkTraffic))
	mux.HandleFunc("GET /api/v1/samba/smart", s.requireSession(s.handleGetSMART))
	mux.HandleFunc("GET /api/v1/samba/hostmetrics", s.requireSession(s.handleGetHostMetrics))
	mux.HandleFunc("GET /api/v1/samba/volumes", s.requireSession(s.handleGetVolumes))
	mux.HandleFunc("GET /api/v1/samba/logs", s.requireSession(s.handleGetSambaLogs))
	mux.HandleFunc("GET /api/v1/samba/logs/files", s.requireSession(s.handleGetFileOps))
	mux.HandleFunc("GET /api/v1/samba/logs/download", s.requireSession(s.handleDownloadSambaLog))

	mux.HandleFunc("GET /api/v1/audit/recent", s.requireSession(s.handleAuditRecent))
	mux.HandleFunc("GET /api/v1/audit/export", s.requireSession(s.handleAuditExport))

	mux.HandleFunc("GET /api/v1/samba/users", s.requireSession(s.handleListUsers))
	mux.HandleFunc("POST /api/v1/samba/users", s.requireSession(s.requireCSRF(s.handleCreateUser)))
	mux.HandleFunc("GET /api/v1/samba/groups", s.requireSession(s.handleListGroups))
	mux.HandleFunc("POST /api/v1/samba/groups", s.requireSession(s.requireCSRF(s.handleCreateGroup)))
	mux.HandleFunc("DELETE /api/v1/samba/groups/{group}", s.requireSession(s.requireCSRF(s.handleDeleteGroup)))
	mux.HandleFunc("POST /api/v1/samba/users/{username}/enable", s.requireSession(s.requireCSRF(s.handleSetUserEnabled(true))))
	mux.HandleFunc("POST /api/v1/samba/users/{username}/disable", s.requireSession(s.requireCSRF(s.handleSetUserEnabled(false))))
	mux.HandleFunc("POST /api/v1/samba/users/{username}/password", s.requireSession(s.requireCSRF(s.handleSetUserPassword)))
	mux.HandleFunc("POST /api/v1/samba/users/{username}/delete-auth", s.requireSession(s.requireCSRF(s.handleDeleteSambaAuth)))
	mux.HandleFunc("POST /api/v1/samba/users/{username}/delete-unix", s.requireSession(s.requireCSRF(s.handleDeleteUnixAccount)))
	mux.HandleFunc("POST /api/v1/samba/groups/{group}/members/{username}", s.requireSession(s.requireCSRF(s.handleAddGroupMember)))
	mux.HandleFunc("DELETE /api/v1/samba/groups/{group}/members/{username}", s.requireSession(s.requireCSRF(s.handleRemoveGroupMember)))

	mux.HandleFunc("GET /api/v1/samba/shares", s.requireSession(s.handleListShares))
	mux.HandleFunc("POST /api/v1/samba/shares", s.requireSession(s.requireCSRF(s.handleCreateShare)))
	mux.HandleFunc("PUT /api/v1/samba/shares/{name}", s.requireSession(s.requireCSRF(s.handleUpdateShare)))
	mux.HandleFunc("DELETE /api/v1/samba/shares/{name}", s.requireSession(s.requireCSRF(s.handleDeleteShare)))
	mux.HandleFunc("POST /api/v1/samba/shares/{name}/enable", s.requireSession(s.requireCSRF(s.handleSetShareEnabled(true))))
	mux.HandleFunc("POST /api/v1/samba/shares/{name}/disable", s.requireSession(s.requireCSRF(s.handleSetShareEnabled(false))))

	mux.HandleFunc("GET /api/v1/samba/conf", s.requireSession(s.handleGetConf))
	mux.HandleFunc("POST /api/v1/samba/conf/validate", s.requireSession(s.requireCSRF(s.handleValidateConf)))
	mux.HandleFunc("POST /api/v1/samba/conf/clean", s.requireSession(s.requireCSRF(s.handleCleanConf)))
	mux.HandleFunc("PUT /api/v1/samba/conf", s.requireSession(s.requireCSRF(s.handleApplyConf)))
	mux.HandleFunc("GET /api/v1/samba/conf/backups", s.requireSession(s.handleListConfBackups))
	mux.HandleFunc("POST /api/v1/samba/conf/backups", s.requireSession(s.requireCSRF(s.handleCreateConfBackupNow)))
	mux.HandleFunc("GET /api/v1/samba/conf/backups/{name}/download", s.requireSession(s.handleDownloadConfBackup))
	mux.HandleFunc("POST /api/v1/samba/conf/backups/{name}/restore", s.requireSession(s.requireCSRF(s.handleRestoreConfBackup)))

	mux.HandleFunc("GET /api/v1/files", s.requireSession(s.handleListFiles))
	mux.HandleFunc("GET /api/v1/files/stat", s.requireSession(s.handleStatFile))
	mux.HandleFunc("GET /api/v1/files/download", s.requireSession(s.handleDownloadFile))
	mux.HandleFunc("POST /api/v1/files/mkdir", s.requireSession(s.requireCSRF(s.handleMkdir)))
	mux.HandleFunc("POST /api/v1/files/touch", s.requireSession(s.requireCSRF(s.handleTouch)))
	mux.HandleFunc("POST /api/v1/files/rename", s.requireSession(s.requireCSRF(s.handleRename)))
	mux.HandleFunc("POST /api/v1/files/copy", s.requireSession(s.requireCSRF(s.handleCopy)))
	mux.HandleFunc("POST /api/v1/files/move", s.requireSession(s.requireCSRF(s.handleMove)))
	mux.HandleFunc("POST /api/v1/files/delete", s.requireSession(s.requireCSRF(s.handleDeleteFiles)))
	mux.HandleFunc("POST /api/v1/files/compress", s.requireSession(s.requireCSRF(s.handleCompress)))
	mux.HandleFunc("POST /api/v1/files/extract", s.requireSession(s.requireCSRF(s.handleExtract)))
	mux.HandleFunc("GET /api/v1/files/read", s.requireSession(s.handleReadFile))
	mux.HandleFunc("POST /api/v1/files/write", s.requireSession(s.requireCSRF(s.handleWriteFile)))
	mux.HandleFunc("POST /api/v1/files/permissions", s.requireSession(s.requireCSRF(s.handleSetPermissions)))
	mux.HandleFunc("POST /api/v1/files/upload", s.requireSession(s.requireCSRF(s.handleUploadFile)))

	mux.Handle("/", spaHandler{root: s.web, fileServer: http.FileServerFS(s.web), apiNotFound: s.handleAPINotFound, htmlAttrs: s.htmlAttrs})

	return chain(mux, requestID, recoverPanic(s.logger), securityHeaders, accessLog(s.logger), limitBody)
}

// requireSession resolves the session cookie and rejects the request with
// 401 if it is missing, invalid, or expired. Handlers behind this wrapper
// can assume sessionFrom(r.Context()) is non-nil.
func (s *Server) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(auth.SessionCookieName)
		if err != nil {
			s.apiError(w, r, http.StatusUnauthorized, "unauthorized", nil)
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
			s.apiError(w, r, http.StatusUnauthorized, "unauthorized", nil)
			return
		}
		next.ServeHTTP(w, r.WithContext(withSession(r.Context(), sess)))
	}
}

// sessionEnded tells a session that is over from one that couldn't be
// looked up: only the first logs anybody out.
func sessionEnded(err error) bool {
	return errors.Is(err, auth.ErrInvalidSession) || errors.Is(err, auth.ErrSessionExpired)
}

// requireCSRF checks the client-echoed CSRF token for state-changing
// requests. It must sit behind requireSession, which populates the
// session the token is validated against.
//
// A rejection here is audited like any other denial -- found missing
// during a live security pass: a wrong/missing token produced a clean
// 403 but left zero trace in the audit log, silently dropping exactly
// the kind of denied, security-relevant attempt the log exists to
// capture (a stolen or replayed request without a valid token, or a
// genuine CSRF attempt). "csrf.rejected" always lands under the
// Audit screen's "Denied" category regardless of its own name, since
// categoryClauses checks result != 'ok' before ever looking at the
// action prefix.
func (s *Server) requireCSRF(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		sess := sessionFrom(ctx)
		got := r.Header.Get(auth.CSRFHeaderName)
		if sess == nil || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRFToken)) != 1 {
			actor := "system"
			if sess != nil {
				actor = sess.Username
			}
			s.audit.Log(ctx, audit.Entry{
				Actor: actor, Action: "csrf.rejected", Target: r.URL.Path,
				Result: audit.ResultDenied, IP: clientIP(r, s.cfg.Server.TrustedProxies),
				RequestID: requestIDFrom(ctx),
			})
			s.apiError(w, r, http.StatusForbidden, "csrf_invalid", nil)
			return
		}
		// From here on something is changed. A client that hangs up must not
		// stop it halfway (a new password stored, the other sessions left
		// open); every command has its own time limit.
		next.ServeHTTP(w, r.WithContext(context.WithoutCancel(ctx)))
	}
}

// setSessionCookie sends the session cookie. Without remember it has no
// expiry date, so the browser drops it when it is closed; the server ends
// the session at sess.ExpiresAt (or when idle) either way.
func (s *Server) setSessionCookie(w http.ResponseWriter, value string, sess *auth.Session, remember bool) {
	c := &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.Security.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	}
	if remember {
		c.Expires = sess.ExpiresAt
	}
	http.SetCookie(w, c)
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.Security.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}
