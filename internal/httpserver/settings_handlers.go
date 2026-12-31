package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/auth"
	"github.com/buadamlaz/sambly/internal/ratelimit"
	"github.com/buadamlaz/sambly/internal/samba"
	"github.com/buadamlaz/sambly/locales"
)

// settingsDefaults are the hardcoded fallbacks for any key not yet
// written to the settings table -- a fresh install with an empty table
// still behaves sensibly with no seed migration required.
var settingsDefaults = map[string]string{
	"default_locale":            "en",
	"default_theme":             "light",
	"default_accent":            "#00BBAB",
	"date_format":               "ymd_24h",
	"default_view":              "list",
	"show_hidden":               "false",
	"session_timeout_minutes":   "30",
	"login_lockout":             "5:15",
	"audit_enabled":             "true",
	"audit_retention_days":      "30",
	"confirm_dangerous_actions": "true",
	"share_default_create_mask": "0660",
	"share_default_dir_mask":    "0770",
	"share_default_recycle":     "true",
	"share_default_veto":        "true",
	"disk_alert_threshold":      "80",
	"conf_backup_keep":          strconv.Itoa(samba.DefaultConfBackups),
	"update_check":              "true",
}

// settingsAllowed is the closed set of valid values per key -- the same
// narrow-validation approach used everywhere else in this app (service
// control, protocol choices): an unrecognized key or an out-of-set
// value is rejected rather than silently stored. login_lockout bundles
// attempts and window into one closed choice (matching the design's own
// three-option select) rather than two free-form numbers -- see
// ratelimit.ParseLockoutValue.
var settingsAllowed = map[string]map[string]bool{
	"default_locale":            available(),
	"default_theme":             {"light": true, "dark": true, "system": true},
	"default_accent":            {"#00BBAB": true, "#4F63FF": true, "#7C3AED": true, "#D97706": true, "#475569": true}, // theme.js: ACCENTS
	"date_format":               {"ymd_24h": true, "dmy_24h": true, "mdy_12h": true},
	"default_view":              {"list": true, "grid": true},
	"show_hidden":               {"true": true, "false": true},
	"session_timeout_minutes":   {"15": true, "30": true, "120": true},
	"login_lockout":             {"3:15": true, "5:15": true, "10:60": true},
	"audit_enabled":             {"true": true, "false": true},
	"audit_retention_days":      {"7": true, "30": true, "60": true, "90": true},
	"confirm_dangerous_actions": {"true": true, "false": true},
	"share_default_recycle":     {"true": true, "false": true},
	"share_default_veto":        {"true": true, "false": true},
	"disk_alert_threshold":      {"70": true, "75": true, "80": true, "85": true, "90": true, "95": true},
	"update_check":              {"true": true, "false": true},
	"conf_backup_keep":          {"10": true, "20": true, "50": true, "100": true},
}

// available is the set of languages Sambly speaks.
func available() map[string]bool {
	out := map[string]bool{}
	dirs, _ := fs.ReadDir(locales.FS, ".")
	for _, d := range dirs {
		out[d.Name()] = true
	}
	return out
}

// settingsPattern validates keys whose valid values aren't a small
// enumerable set -- currently just the two share-default octal masks,
// which follow the same 3-4 digit shape samba.ValidShareMode enforces
// for a share's own mode.
var settingsPattern = map[string]*regexp.Regexp{
	"share_default_create_mask": regexp.MustCompile(`^[0-3]?[0-7]{3}$`),
	"share_default_dir_mask":    regexp.MustCompile(`^[0-3]?[0-7]{3}$`),
}

// validSetting reports whether value may be stored under key.
func validSetting(key, value string) bool {
	if allowed, known := settingsAllowed[key]; known {
		return allowed[value]
	}
	pattern, known := settingsPattern[key]
	return known && pattern.MatchString(value)
}

// ValidSettings returns the stored settings that can be used. The rest --
// from a damaged or hand-edited database -- counts as not set, so that no
// value can lock everybody out or switch a protection off.
func ValidSettings(stored map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range stored {
		if validSetting(k, v) {
			out[k] = v
		}
	}
	return out
}

// currentSettings returns every setting: the stored value, or what is in
// force without one.
func (s *Server) currentSettings(ctx context.Context) (map[string]string, error) {
	stored, err := s.settings.All(ctx)
	if err != nil {
		return nil, err
	}
	out := maps.Clone(settingsDefaults)
	// These three start from the config file.
	out["default_locale"] = s.cfg.I18n.DefaultLocale
	out["session_timeout_minutes"] = strconv.Itoa(int(s.cfg.Security.SessionIdleTimeout.Minutes()))
	out["login_lockout"] = fmt.Sprintf("%d:%d", s.cfg.Security.LoginMaxAttempts, int(s.cfg.Security.LoginLockoutWindow.Minutes()))
	maps.Copy(out, ValidSettings(stored))
	return out, nil
}

// handleGetSettings is deliberately reachable without a session: the login
// screen itself needs the site's language and look before anyone has
// authenticated (and is told nothing else), exactly like
// GET /api/v1/i18n/{locale} and GET /api/v1/setup/status.
func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	out, err := s.currentSettings(r.Context())
	if err != nil {
		s.logger.ErrorContext(r.Context(), "loading settings", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if !s.signedIn(r) {
		maps.DeleteFunc(out, func(k, _ string) bool {
			return k != "default_locale" && k != "date_format" && k != "default_theme" && k != "default_accent"
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// siteDefault returns one setting for a page or message that has to appear
// in any case.
func (s *Server) siteDefault(ctx context.Context, key string) string {
	if s.settings != nil {
		if all, err := s.currentSettings(ctx); err == nil {
			return all[key]
		}
	}
	return settingsDefaults[key]
}

// signedIn reports whether a request to a public route comes with a session.
func (s *Server) signedIn(r *http.Request) bool {
	cookie, err := r.Cookie(auth.SessionCookieName)
	if err != nil {
		return false
	}
	_, err = s.sessions.Validate(r.Context(), cookie.Value)
	return err == nil
}

// handleUpdateSettings writes one or more application-wide defaults.
// Every key in the request is validated against settingsAllowed before
// any of them are written, so a request with one bad key changes
// nothing rather than applying a partial update.
func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req map[string]string
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req) == 0 {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	for key, value := range req {
		if !validSetting(key, value) {
			s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
			return
		}
	}

	// Turning the audit log on comes first and turning it off last, so
	// everything else in the same request is recorded either way.
	keys := slices.Sorted(maps.Keys(req))
	if v, ok := req["audit_enabled"]; ok {
		keys = slices.DeleteFunc(keys, func(k string) bool { return k == "audit_enabled" })
		if v == "true" {
			keys = append([]string{"audit_enabled"}, keys...)
		} else {
			keys = append(keys, "audit_enabled")
		}
	}
	for _, key := range keys {
		value := req[key]
		err := s.settings.Set(ctx, key, value)
		if err == nil && key == "audit_enabled" && value == "true" {
			s.applyLiveSetting(key, value)
		}
		result, detail := audit.ResultOK, "value="+value
		if err != nil {
			result, detail = audit.ResultError, err.Error()
		}
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "settings.updated", Target: key,
			Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})
		if err != nil {
			s.logger.ErrorContext(ctx, "saving setting", "key", key, "error", err)
			s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
			return
		}
		// A handful of keys back a live in-process value rather than
		// something only read at the next request/restart -- applied
		// only after the audit entry above, so disabling audit logging
		// itself is still the one thing guaranteed to be recorded.
		s.applyLiveSetting(key, value)
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": true})
}

// applyLiveSetting pushes a just-saved setting into the in-memory
// component that actually enforces it, so the change takes effect
// immediately rather than only after a restart. Every key here was
// already validated by handleUpdateSettings, so parsing failures below
// are unreachable in practice, not a case to surface to the caller.
func (s *Server) applyLiveSetting(key, value string) {
	switch key {
	case "session_timeout_minutes":
		if minutes, err := strconv.Atoi(value); err == nil && minutes > 0 {
			s.sessions.SetIdleTimeout(time.Duration(minutes) * time.Minute)
		}
	case "login_lockout":
		if attempts, window, ok := ratelimit.ParseLockoutValue(value); ok {
			s.limiter.SetLimits(attempts, window)
		}
	case "audit_enabled":
		s.audit.SetEnabled(value == "true")
	case "conf_backup_keep":
		if n, err := strconv.Atoi(value); err == nil {
			samba.SetConfBackupKeep(n)
		}
	case "audit_retention_days":
		// Prune immediately on a shorter retention rather than waiting for
		// the next hourly tick (cmd/sambly/main.go) -- detached from the
		// request so saving the setting doesn't wait on a DELETE.
		if days, err := strconv.Atoi(value); err == nil && days > 0 {
			go func() {
				n, err := s.audit.PruneOlderThan(context.Background(), days)
				if err != nil {
					s.logger.Error("audit retention: pruning after settings change", "error", err)
				} else if n > 0 {
					s.logger.Info("audit retention: pruned after settings change", "deleted", n, "retention_days", days)
				}
			}()
		}
	}
}
