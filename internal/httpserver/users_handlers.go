package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/samba"
)

// optionalTime renders a zero time.Time as null and anything else as
// RFC3339 UTC -- the same "let the frontend format it per the admin's
// chosen date/time setting" convention already used for smb.conf's
// modified_at and every audit timestamp.
func optionalTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	users, err := samba.ListUsers(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "listing samba users", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	managed, err := s.managedUsers.AllManaged(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "listing managed users", "error", err)
		s.apiError(w, r, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	out := make([]map[string]any, 0, len(users))
	for _, u := range users {
		out = append(out, map[string]any{
			"username":          u.Username,
			"enabled":           u.Enabled,
			"password_last_set": optionalTime(u.PasswordLastSet),
			"managed":           managed[u.Username],
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

type createUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// validSambaPassword: Windows clients stop at 127 characters, smbpasswd
// reads one line of at most 255 bytes, and a control character would end
// or alter that line.
func validSambaPassword(p string) bool {
	return utf8.RuneCountInString(p) <= 127 && len(p) <= 255 && strings.IndexFunc(p, unicode.IsControl) < 0
}

// leftoverAccount reports whether username is a Unix account Sambly
// created that no longer has a Samba entry.
func (s *Server) leftoverAccount(ctx context.Context, username string) (bool, error) {
	managed, err := s.managedUsers.IsManaged(ctx, username)
	if err != nil || !managed {
		return false, err
	}
	users, err := samba.ListUsers(ctx)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(users, func(u samba.User) bool { return u.Username == username }), nil
}

// handleCreateUser provisions a Sambly-managed Samba user: a restricted
// Unix backing account (internal/samba.CreateUnixAccount) plus a Samba
// passdb entry set to the administrator-supplied password and left
// enabled (internal/samba.CreateSambaAuth) -- see docs/SECURITY.md:
// "Samba user lifecycle." The password is only ever held in memory for
// the duration of this request; it is never logged, stored, or echoed
// back.
func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req createUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil ||
		!samba.ValidUnixName(req.Username) || utf8.RuneCountInString(req.Password) < minPasswordLength {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	if !validSambaPassword(req.Password) {
		s.apiError(w, r, http.StatusBadRequest, "smb_password_invalid", nil)
		return
	}

	s.accountMu.Lock()
	defer s.accountMu.Unlock()

	exists, err := samba.UnixUserExists(ctx, req.Username)
	if err != nil {
		s.logger.ErrorContext(ctx, "checking existing unix account", "username", req.Username, "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	if exists {
		// Sambly only ever manages Unix accounts it created itself --
		// never silently adopt one that already exists on the host. One it
		// did create, left over when only the Samba half of a user was
		// deleted, is simply used again.
		reuse, err := s.leftoverAccount(ctx, req.Username)
		if err != nil {
			s.logger.ErrorContext(ctx, "checking leftover unix account", "username", req.Username, "error", err)
			s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
			return
		}
		if !reuse {
			s.apiError(w, r, http.StatusConflict, "unix_account_exists", nil)
			return
		}
	} else if err := s.createManagedAccount(ctx, req.Username); err != nil {
		s.logger.ErrorContext(ctx, "creating unix account", "username", req.Username, "error", err)
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "user.created", Target: req.Username,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	if err := samba.CreateSambaAuth(ctx, req.Username, req.Password); err != nil {
		s.logger.ErrorContext(ctx, "creating samba auth", "username", req.Username, "error", err)
		// Roll back the Unix account so a failed creation doesn't leave an
		// orphaned account with no working Samba entry -- best-effort;
		// its own failure is logged but doesn't change the response.
		if exists {
			// it was there before; leave it
		} else if rbErr := samba.DeleteUnixAccount(context.WithoutCancel(ctx), req.Username); rbErr != nil {
			s.logger.ErrorContext(ctx, "rolling back unix account after failed samba auth creation", "username", req.Username, "error", rbErr)
		} else if rbErr := s.managedUsers.Unmark(context.WithoutCancel(ctx), req.Username); rbErr != nil {
			s.logger.ErrorContext(ctx, "unmarking managed user", "username", req.Username, "error", rbErr)
		}
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "user.created", Target: req.Username,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "user.created", Target: req.Username,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: "Unix account + Samba entry created"})

	writeJSON(w, http.StatusCreated, map[string]any{"username": req.Username, "enabled": true, "managed": true,
		"password_last_set": time.Now().UTC().Format(time.RFC3339)})
}

// createManagedAccount makes the Unix account and notes that it is Sambly's.
// The note comes first: should the work be cut off in between, the name can
// still be used again.
func (s *Server) createManagedAccount(ctx context.Context, name string) error {
	if err := s.managedUsers.Mark(ctx, name); err != nil {
		return err
	}
	err := samba.CreateUnixAccount(ctx, name)
	if err != nil {
		if unmarkErr := s.managedUsers.Unmark(context.WithoutCancel(ctx), name); unmarkErr != nil {
			s.logger.ErrorContext(ctx, "unmarking managed user", "username", name, "error", unmarkErr)
		}
	}
	return err
}

// accountMissing answers with 404 if err says that the user or group isn't
// there.
func (s *Server) accountMissing(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, samba.ErrNoSuchUser):
		s.apiError(w, r, http.StatusNotFound, "user_not_found", nil)
	case errors.Is(err, samba.ErrNoSuchGroup):
		s.apiError(w, r, http.StatusNotFound, "group_not_found", nil)
	default:
		return false
	}
	return true
}

// handleSetUserPassword resets a Samba user's passdb password
// (internal/samba.SetUserPassword, `smbpasswd -s`). Safe for both
// Sambly-managed and externally managed accounts -- it never touches
// the Unix account. The submitted password is never logged or stored;
// the audit entry records only the actor and target username.
func (s *Server) handleSetUserPassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	username := r.PathValue("username")
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil ||
		!samba.ValidUnixName(username) || utf8.RuneCountInString(req.Password) < minPasswordLength {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	if !validSambaPassword(req.Password) {
		s.apiError(w, r, http.StatusBadRequest, "smb_password_invalid", nil)
		return
	}

	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	err := samba.SetUserPassword(ctx, username, req.Password)
	result, detail := audit.ResultOK, ""
	if err != nil {
		result, detail = audit.ResultError, err.Error()
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "user.password_changed", Target: username,
		Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})

	if err != nil {
		s.logger.ErrorContext(ctx, "setting samba user password", "username", username, "error", err)
		if errors.Is(err, samba.ErrNoSuchUser) {
			s.apiError(w, r, http.StatusNotFound, "user_not_found", nil)
			return
		}
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	// Whoever is connected with the old password would stay so.
	s.killUserSessions(ctx, username, sess.Username, ip)
	writeJSON(w, http.StatusOK, map[string]any{"username": username, "password_changed": true,
		"password_last_set": time.Now().UTC().Format(time.RFC3339)})
}

// handleDeleteSambaAuth is step 1 of account deletion: remove the Samba
// passdb entry. Safe for both Sambly-managed and externally managed
// users -- it never touches the Unix account either way.
func (s *Server) handleDeleteSambaAuth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	username := r.PathValue("username")
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	if !samba.ValidUnixName(username) {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	err := samba.DeleteSambaAuth(ctx, username)
	result, detail := audit.ResultOK, ""
	if err != nil {
		result, detail = audit.ResultError, err.Error()
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "user.deleted", Target: username,
		Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})

	if err != nil {
		s.logger.ErrorContext(ctx, "deleting samba auth", "username", username, "error", err)
		if s.accountMissing(w, r, err) {
			return
		}
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	s.killUserSessions(ctx, username, sess.Username, ip)
	s.authRemoved.Store(username, true)

	managed, err := s.managedUsers.IsManaged(ctx, username)
	if err != nil {
		s.logger.ErrorContext(ctx, "checking managed status", "username", username, "error", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"username": username, "auth_deleted": true, "managed": managed})
}

// handleDeleteUnixAccount is step 2, optional and separately confirmed:
// remove the Unix backing account. Sambly manages Samba accounts full
// stop -- it doesn't matter whether Sambly itself created the Unix
// account behind one or it already existed on the host. But it has to be a
// Samba user's: one Sambly made, one that is in Samba's database, or one
// whose entry was just deleted here (step 1). Never root or a service
// account.
func (s *Server) handleDeleteUnixAccount(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	username := r.PathValue("username")
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	if !samba.ValidUnixName(username) {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	allowed, err := s.managedUsers.IsManaged(ctx, username)
	if _, removed := s.authRemoved.Load(username); err == nil && (removed || !allowed) {
		allowed = removed || slices.ContainsFunc(s.sambaUsers(ctx), func(u samba.User) bool { return u.Username == username })
	}
	if err == nil && !allowed {
		if exists, err := samba.UnixUserExists(ctx, username); err == nil && !exists {
			s.apiError(w, r, http.StatusNotFound, "user_not_found", nil)
			return
		}
		s.apiError(w, r, http.StatusForbidden, "user_protected", nil)
		return
	}
	if err == nil {
		err = samba.DeleteUnixAccount(ctx, username)
	}
	result, detail := audit.ResultOK, ""
	if err != nil {
		result, detail = audit.ResultError, err.Error()
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "user.unix_account_removed", Target: username,
		Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})

	if err != nil {
		s.logger.ErrorContext(ctx, "deleting unix account", "username", username, "error", err)
		if errors.Is(err, samba.ErrProtected) {
			s.apiError(w, r, http.StatusForbidden, "user_protected", nil)
		} else {
			s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		}
		return
	}

	s.authRemoved.Delete(username)
	if err := s.managedUsers.Unmark(ctx, username); err != nil {
		s.logger.ErrorContext(ctx, "unmarking managed user", "username", username, "error", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"username": username, "unix_account_removed": true})
}

func (s *Server) handleAddGroupMember(w http.ResponseWriter, r *http.Request) {
	s.groupMembership(w, r, true)
}

func (s *Server) handleRemoveGroupMember(w http.ResponseWriter, r *http.Request) {
	s.groupMembership(w, r, false)
}

func (s *Server) groupMembership(w http.ResponseWriter, r *http.Request, add bool) {
	ctx := r.Context()
	group := r.PathValue("group")
	username := r.PathValue("username")
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	if !samba.ValidUnixName(group) || !samba.ValidUnixName(username) {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	if exists, err := samba.UnixUserExists(ctx, username); err == nil && !exists {
		s.apiError(w, r, http.StatusNotFound, "user_not_found", nil)
		return
	}
	action := "group.member.added"
	if !add {
		action = "group.member.removed"
	}
	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	err := samba.ChangeGroupMember(ctx, group, username, add)

	result, detail := audit.ResultOK, ""
	if err != nil {
		result, detail = audit.ResultError, err.Error()
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: action, Target: group + ": " + username,
		Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})

	if err != nil {
		s.logger.ErrorContext(ctx, "changing group membership", "group", group, "username", username, "add", add, "error", err)
		if s.accountMissing(w, r, err) {
			return
		}
		if errors.Is(err, samba.ErrProtected) {
			s.apiError(w, r, http.StatusForbidden, "group_protected", nil)
		} else {
			s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		}
		return
	}
	if !add {
		// An open session keeps the groups it had at login.
		s.killUserSessions(ctx, username, sess.Username, ip)
	}
	writeJSON(w, http.StatusOK, map[string]any{"group": group, "username": username, "member": add})
}

type createGroupRequest struct {
	Name string `json:"name"`
}

// handleCreateGroup creates a plain Unix group (internal/samba.CreateGroup,
// `groupadd`) with no explicit GID -- system defaults land it in the same
// regular range ListGroups already filters to.
func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req createGroupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !samba.ValidUnixName(req.Name) || samba.IsShareGroup(req.Name) {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	gid, err := samba.CreateGroup(ctx, req.Name)
	result, detail := audit.ResultOK, ""
	if err != nil {
		result, detail = audit.ResultError, err.Error()
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "group.created", Target: req.Name,
		Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})

	if err != nil {
		s.logger.ErrorContext(ctx, "creating group", "name", req.Name, "error", err)
		if errors.Is(err, samba.ErrGroupExists) {
			s.apiError(w, r, http.StatusConflict, "group_exists", nil)
			return
		}
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"name": req.Name, "gid": gid})
}

// handleDeleteGroup removes a Unix group (internal/samba.DeleteGroup,
// `groupdel`) -- never touches any user account, including members'
// membership in other groups.
func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	group := r.PathValue("group")
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	if !samba.ValidUnixName(group) {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	var members []string
	if groups, err := samba.ListGroups(ctx); err == nil {
		for _, g := range groups {
			if g.Name == group {
				members = g.Members
			}
		}
	}
	err := samba.DeleteGroup(ctx, group)
	result, detail := audit.ResultOK, ""
	if err != nil {
		result, detail = audit.ResultError, err.Error()
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "group.deleted", Target: group,
		Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})

	if err != nil {
		s.logger.ErrorContext(ctx, "deleting group", "name", group, "error", err)
		if s.accountMissing(w, r, err) {
			return
		}
		if errors.Is(err, samba.ErrProtected) {
			s.apiError(w, r, http.StatusForbidden, "group_protected", nil)
			return
		}
		if errors.Is(err, samba.ErrGroupIsPrimary) {
			s.apiError(w, r, http.StatusConflict, "group_is_primary", nil)
			return
		}
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	// An open session keeps the groups it had at login.
	for _, m := range members {
		s.killUserSessions(ctx, m, sess.Username, ip)
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": group, "deleted": true})
}

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := samba.ListGroups(r.Context())
	if err != nil {
		s.logger.ErrorContext(r.Context(), "listing groups", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	out := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		out = append(out, map[string]any{
			"name":    g.Name,
			"gid":     g.GID,
			"members": g.Members,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": out})
}

func (s *Server) handleSetUserEnabled(enabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		username := r.PathValue("username")
		sess := sessionFrom(ctx)
		ip := clientIP(r, s.cfg.Server.TrustedProxies)

		if !samba.ValidUnixName(username) {
			s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
			return
		}

		s.accountMu.Lock()
		defer s.accountMu.Unlock()
		err := samba.SetUserEnabled(ctx, username, enabled)

		action, result, detail := "user.enabled", audit.ResultOK, ""
		if !enabled {
			action = "user.disabled"
		}
		if err != nil {
			result = audit.ResultError
			detail = err.Error()
		}
		s.audit.Log(ctx, audit.Entry{
			Actor: sess.Username, Action: action, Target: username,
			Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail,
		})

		if err != nil {
			s.logger.ErrorContext(ctx, "toggling samba user", "username", username, "enabled", enabled, "error", err)
			if s.accountMissing(w, r, err) {
				return
			}
			s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
			return
		}

		// Disabling only blocks the *next* login -- Samba doesn't revoke
		// a session already authenticated before the passdb entry
		// changed. Close every live connection this user already has
		// open too, so "disabled" actually means disconnected, not just
		// "can't reconnect."
		if !enabled {
			s.killUserSessions(ctx, username, sess.Username, ip)
		}

		writeJSON(w, http.StatusOK, map[string]any{"username": username, "enabled": enabled})
	}
}

// killUserSessions ends every live session of username by stopping the
// smbd process that serves it. Closing just its shares isn't enough: the
// session itself stays logged in and can open them again. Best-effort and
// silent on a failure -- logged and audited individually, but never
// surfaced as the request's own error, since the change itself already
// succeeded by the time this runs. A user who simply isn't connected right
// now (the common case) has nothing to end.
func (s *Server) killUserSessions(ctx context.Context, username, actor, ip string) {
	st, err := samba.GetSmbStatus(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "smbstatus while ending user sessions", "username", username, "error", err)
		return
	}
	done := map[string]bool{}
	for _, sess := range st.Sessions {
		if !strings.EqualFold(sess.Username, username) || done[sess.PID] {
			continue
		}
		done[sess.PID] = true
		result, detail := audit.ResultOK, "pid="+sess.PID+" ip="+sess.IP
		if err := samba.EndSession(ctx, sess.PID); err != nil {
			result, detail = audit.ResultError, err.Error()
			s.logger.ErrorContext(ctx, "ending session", "username", username, "pid", sess.PID, "error", err)
		}
		s.audit.Log(ctx, audit.Entry{Actor: actor, Action: "session.disconnected", Target: username,
			Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})
	}
}

// sambaUsers is ListUsers for callers to whom a failure means "none".
func (s *Server) sambaUsers(ctx context.Context) []samba.User {
	users, err := samba.ListUsers(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "listing samba users", "error", err)
	}
	return users
}
