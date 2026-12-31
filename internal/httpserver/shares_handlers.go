package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/diskstat"
	"github.com/buadamlaz/sambly/internal/files"
	"github.com/buadamlaz/sambly/internal/samba"
)

// shareConfigPath resolves the real, running smb.conf path the same way
// handleSambaTestparm already does -- discovered via `smbd -b`, falling
// back to the configured default.
func (s *Server) shareConfigPath(r *http.Request) string {
	return samba.FindConf(r.Context(), s.cfg.Samba.ConfigPath).Path
}

func shareJSON(sh samba.Share, usagePercent *int) map[string]any {
	out := map[string]any{
		// Text written by hand may be in an old 8-bit encoding.
		"name": files.EncodeName(sh.Name), "path": files.EncodeName(sh.Path), "comment": files.EncodeName(sh.Comment),
		"enabled": sh.Enabled, "browseable": sh.Browseable, "read_only": sh.ReadOnly, "guest": sh.Guest,
		"valid_users": encodeAll(sh.ValidUsers),
		"read_users":  encodeAll(sh.ReadUsers), "write_users": encodeAll(sh.WriteUsers),
		"mode": sh.Mode, "create_mask": sh.CreateMask, "extra": encodeAll(sh.Extra),
		"recycle": sh.Recycle, "audit": sh.Audit, "veto": sh.Veto,
		"vfs_other": nonNilStrings(sh.OtherVFS), "kept": sh.Kept, "rev": sh.Rev, "managed": sh.Managed,
	}
	if usagePercent != nil {
		out["disk_used_percent"] = *usagePercent
	} else {
		out["disk_used_percent"] = nil
	}
	return out
}

func encodeAll(v []string) []string {
	out := make([]string, len(v))
	for i, s := range v {
		out[i] = files.EncodeName(s)
	}
	return out
}

// nonNilStrings mirrors the same encoding/json null-vs-[] fix already
// applied to groups' member lists: a share with no valid users must
// still render as [], not null, or a plain JS .includes()/.length call
// on the frontend throws.
func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// prepareShare creates the share's group and directory, or writes the
// error response and returns ok=false. undo reverts whatever was newly
// created, for a share that then can't be saved.
//
// Directory bits alone aren't enough: `valid users` only gates who Samba
// lets connect, the filesystem's own ownership still decides whether the
// resulting operations succeed. So every save syncs the share's dedicated
// group to who's actually entitled right now and gives the root to it.
func (s *Server) prepareShare(w http.ResponseWriter, r *http.Request, sh samba.Share, action string, isNew bool) (root samba.ShareRoot, undo func(), ok bool) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	undo = func() {
		cleanup := context.WithoutCancel(ctx)
		if root.Created {
			samba.RemoveEmptyShareRoot(sh.Path)
		}
		if isNew {
			if err := samba.DeleteShareGroup(cleanup, sh.Name); err != nil {
				s.logger.ErrorContext(ctx, "removing group of a share that could not be created", "share", sh.Name, "error", err)
			}
		}
	}
	if sh.ByHand {
		root.Untouched = true
		return root, func() {}, true
	}
	gid, err := samba.EnsureShareGroup(ctx, sh)
	if err == nil {
		root, err = samba.PrepareShareRoot(sh.Path, sh.Mode, gid, s.cfg.Filesystem.AllowedDirs)
	}
	if err == nil {
		return root, undo, true
	}
	undo()
	s.logger.ErrorContext(ctx, "preparing share root", "path", sh.Path, "error", err)
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: action, Target: sh.Name,
		Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
	switch {
	case errors.Is(err, samba.ErrPathIsFile):
		s.apiError(w, r, http.StatusConflict, "share_path_is_file", nil)
	case errors.Is(err, samba.ErrPathSymlink):
		s.apiError(w, r, http.StatusBadRequest, "share_path_symlink", nil)
	case errors.Is(err, samba.ErrPathOutside):
		s.apiError(w, r, http.StatusBadRequest, "share_path_not_allowed", nil)
	default:
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
	}
	return root, undo, false
}

// sharingPath returns the name of another share that already uses path.
// Each share gives its directory to its own group, so two on one path
// would keep taking it away from each other.
func sharingPath(content, path, exceptName string) string {
	for _, other := range samba.ListShares(content) {
		if !strings.EqualFold(other.Name, exceptName) && samba.CleanSharePath(other.Path) == path {
			return other.Name
		}
	}
	return ""
}

func diskUsagePercent(path string) *int {
	usage, err := diskstat.Stat(path)
	if err != nil {
		return nil
	}
	pct := usage.UsedPercent()
	return &pct
}

func (s *Server) handleListShares(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	content, err := samba.ReadShareConfig(s.shareConfigPath(r))
	if err != nil {
		s.logger.ErrorContext(ctx, "reading smb.conf", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	shares := samba.ListShares(content)
	others := samba.OtherShares(ctx, s.shareConfigPath(r), content)
	if others == nil {
		others = []string{}
	}
	out := make([]map[string]any, 0, len(shares))
	for _, sh := range shares {
		out = append(out, shareJSON(sh, diskUsagePercent(sh.Path)))
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out, "others": others})
}

type shareRequest struct {
	bad string // what validate stumbled over

	// Rev is the version being edited (see samba.Share.Rev).
	Rev string `json:"rev"`

	Name       string   `json:"name"`
	Path       string   `json:"path"`
	Comment    string   `json:"comment"`
	Browseable bool     `json:"browseable"`
	ReadOnly   bool     `json:"read_only"`
	Guest      bool     `json:"guest"`
	ValidUsers []string `json:"valid_users"`
	// ReadUsers/WriteUsers each override the blanket ReadOnly default for
	// one or more of ValidUsers -- see samba.Share's field comment. Both
	// are optional and normally empty.
	ReadUsers  []string `json:"read_users"`
	WriteUsers []string `json:"write_users"`
	Mode       string   `json:"mode"`
	// CreateMask limits new files; it can't allow more than Mode does.
	// Optional: Mode applies (or, on update, the current value stays).
	CreateMask string `json:"create_mask"`
	Recycle    bool   `json:"recycle"`
	Audit      bool   `json:"audit"`
	Veto       bool   `json:"veto"`
}

// confText reports whether v can be the value of one smb.conf line: no
// control characters, and no trailing backslash, which would swallow the
// line after it.
func confText(v string) bool {
	return !strings.HasSuffix(v, `\`) && strings.IndexFunc(v, unicode.IsControl) < 0
}

// andMasks combines two octal modes (already validated) to "0" + 3 digits.
func andMasks(a, b string) string {
	x, _ := strconv.ParseUint(a, 8, 32)
	y, _ := strconv.ParseUint(b, 8, 32)
	return fmt.Sprintf("%04o", x&y&0o777)
}

var macroPattern = regexp.MustCompile(`%[A-Za-z$(]`)

// validate checks everything the wizard itself already enforces
// client-side, again here server-side -- a request never reaches
// smb.conf on the strength of client-side validation alone.
//
// old is the share being edited, or nil. What it has already is accepted even
// if Sambly wouldn't write it itself: leaving something as it is must not
// stand in the way of changing something else.
func (req *shareRequest) validate(allowedDirs []string, old *samba.Share) (samba.Share, string) {
	if old == nil {
		old = &samba.Share{}
	}
	name := strings.TrimSpace(req.Name)
	if old.Name == "" && (!samba.ValidShareName(name) || samba.IsReservedShareName(name)) {
		return samba.Share{}, "validation_error"
	}
	path := files.DecodeName(req.Path)
	samePath := old.Path != "" && path == old.Path
	if !samePath {
		path = samba.CleanSharePath(strings.TrimSpace(path))
	}
	// Samba makes one blank of several and would share another folder.
	if path == "" || !samePath && (!confText(path) || strings.Contains(path, "  ")) {
		return samba.Share{}, "text_invalid"
	}
	// Samba would replace %U and the like, and share another folder than the
	// one prepared here.
	if !samePath && macroPattern.MatchString(path) {
		return samba.Share{}, "share_path_percent"
	}
	if !samePath && !samba.PathAllowed(path, allowedDirs) {
		return samba.Share{}, "share_path_not_allowed"
	}
	mode := strings.TrimSpace(req.Mode)
	// The wizard knows only the last three digits, and cuts the create mask
	// down to them.
	if len(mode) >= 3 && len(old.Mode) >= 3 && mode[len(mode)-3:] == old.Mode[len(old.Mode)-3:] {
		mode = old.Mode
	}
	createMask := strings.TrimSpace(req.CreateMask)
	if createMask != "" && old.CreateMask != "" && mode == old.Mode && createMask == andMasks(old.CreateMask, old.Mode) {
		createMask = old.CreateMask
	}
	if mode != old.Mode && !samba.ValidShareMode(mode) || (createMask != "" && createMask != old.CreateMask && !samba.ValidShareMode(createMask)) {
		return samba.Share{}, "validation_error"
	}
	if createMask != "" && (createMask != old.CreateMask || mode != old.Mode) {
		createMask = andMasks(createMask, mode)
	}
	comment := strings.TrimSpace(files.DecodeName(req.Comment))
	if comment != old.Comment && !confText(comment) {
		return samba.Share{}, "text_invalid"
	}
	var users []string
	for _, u := range req.ValidUsers {
		u = strings.TrimSpace(files.DecodeName(u))
		if u == "" {
			continue
		}
		name := strings.TrimPrefix(u, "@")
		if !samba.ValidUnixName(name) && !slices.Contains(old.ValidUsers, u) {
			req.bad = u
			return samba.Share{}, "share_member_invalid"
		}
		users = append(users, u)
	}
	if len(users) == 0 && !req.Guest && (old.Name == "" || len(old.ValidUsers) > 0 || old.Guest) {
		return samba.Share{}, "share_access_required"
	}

	// read_users/write_users each override the blanket read_only default
	// for specific members -- every entry must also be one of ValidUsers
	// (an override for someone who isn't even granted access is
	// meaningless, and accepting it would let the two lists drift out of
	// sync with what valid_users actually says).
	memberOf := func(u string) bool {
		for _, v := range users {
			if v == u {
				return true
			}
		}
		return false
	}
	parseOverride := func(list, before []string) ([]string, bool) {
		var out []string
		// Someone on the list by hand who isn't a valid user can't be shown,
		// and stays.
		for _, u := range before {
			if !slices.Contains(old.ValidUsers, u) && !slices.Contains(list, files.EncodeName(u)) {
				out = append(out, u)
			}
		}
		for _, u := range list {
			u = strings.TrimSpace(files.DecodeName(u))
			if u == "" {
				continue
			}
			if slices.Contains(before, u) && (memberOf(u) || !slices.Contains(old.ValidUsers, u)) {
				out = append(out, u)
				continue
			}
			name := strings.TrimPrefix(u, "@")
			if !samba.ValidUnixName(name) || !memberOf(u) {
				return nil, false
			}
			out = append(out, u)
		}
		return out, true
	}
	readUsers, ok := parseOverride(req.ReadUsers, old.ReadUsers)
	if !ok {
		return samba.Share{}, "validation_error"
	}
	writeUsers, ok := parseOverride(req.WriteUsers, old.WriteUsers)
	if !ok {
		return samba.Share{}, "validation_error"
	}

	return samba.Share{
		Name: name, Path: path, Comment: comment, Enabled: true,
		Browseable: req.Browseable, ReadOnly: req.ReadOnly, Guest: req.Guest,
		ValidUsers: users, ReadUsers: readUsers, WriteUsers: writeUsers,
		Mode: mode, CreateMask: createMask, Recycle: req.Recycle, Audit: req.Audit, Veto: req.Veto,
	}, ""
}

// unknownMember answers with an error if sh lists a user or group that this
// server doesn't have, other than those in known.
func (s *Server) unknownMember(w http.ResponseWriter, r *http.Request, sh samba.Share, known []string) bool {
	for _, u := range sh.ValidUsers {
		if slices.Contains(known, u) || samba.MemberExists(r.Context(), u) {
			continue
		}
		s.apiError(w, r, http.StatusBadRequest, "share_member_unknown", map[string]string{"name": u})
		return true
	}
	return false
}

func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	var req shareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	sh, errCode := req.validate(s.cfg.Filesystem.AllowedDirs, nil)
	if errCode != "" {
		s.apiError(w, r, http.StatusBadRequest, errCode, map[string]string{"field": "path, comment", "name": req.bad})
		return
	}

	s.shareConfMu.Lock()
	defer s.shareConfMu.Unlock()

	configPath := s.shareConfigPath(r)
	content, err := samba.ReadShareConfig(configPath)
	if err != nil {
		s.logger.ErrorContext(ctx, "reading smb.conf", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	_, exists := samba.FindShare(content, sh.Name)
	if exists || slices.ContainsFunc(samba.OtherShares(ctx, configPath, content), func(n string) bool { return strings.EqualFold(n, sh.Name) }) {
		s.apiError(w, r, http.StatusConflict, "share_name_exists", nil)
		return
	}

	if other := sharingPath(content, sh.Path, sh.Name); other != "" {
		s.apiError(w, r, http.StatusConflict, "share_path_in_use", map[string]string{"name": other})
		return
	}

	if s.unknownMember(w, r, sh, nil) {
		return
	}
	// Taking over a folder that holds other shares, or lies in one, would lock
	// their users out.
	if _, err := os.Stat(sh.Path); err == nil {
		sh.ByHand = len(samba.OverlappingShares(content, sh.Path, sh.Name)) > 0
	}
	newContent := samba.SyncShareAudit(content, samba.ApplyCreateShare(content, sh), sh.Name)
	if !s.onlyThisShare(w, r, configPath, newContent, "share.created", samba.ShareChange{Name: sh.Name}) {
		return
	}
	root, undo, ok := s.prepareShare(w, r, sh, "share.created", true)
	if !ok {
		return
	}

	if !s.finishShareWrite(w, r, configPath, newContent, "share.created", sh.Name, sh, http.StatusCreated, root.Untouched) {
		undo()
	}
}

func (s *Server) handleUpdateShare(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := files.DecodeName(r.PathValue("name"))

	var req shareRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	s.shareConfMu.Lock()
	defer s.shareConfMu.Unlock()

	configPath := s.shareConfigPath(r)
	content, err := samba.ReadShareConfig(configPath)
	if err != nil {
		s.logger.ErrorContext(ctx, "reading smb.conf", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	existing, exists := samba.FindShare(content, name)
	if !exists {
		s.apiError(w, r, http.StatusNotFound, "share_not_found", nil)
		return
	}
	if req.Rev != existing.Rev {
		s.apiError(w, r, http.StatusConflict, "share_changed", nil)
		return
	}
	req.Name = existing.Name // fixed at creation; the wizard never offers to rename
	sh, errCode := req.validate(s.cfg.Filesystem.AllowedDirs, &existing)
	if errCode != "" {
		s.apiError(w, r, http.StatusBadRequest, errCode, map[string]string{"field": "path, comment", "name": req.bad})
		return
	}
	// Whoever is already on the list may have vanished since; that must not
	// make the share uneditable.
	if s.unknownMember(w, r, sh, existing.ValidUsers) {
		return
	}
	sh.Enabled = existing.Enabled // enable/disable has its own dedicated endpoint
	sh.Extra = existing.Extra
	if sh.CreateMask == "" && existing.CreateMask != "" {
		if sh.CreateMask = existing.CreateMask; sh.Mode != existing.Mode {
			sh.CreateMask = andMasks(existing.CreateMask, sh.Mode)
		}
	}
	// Only a path that changes: an older pair on one path stays editable.
	moved := samba.CleanSharePath(existing.Path) != samba.CleanSharePath(sh.Path)
	if moved {
		if other := sharingPath(content, sh.Path, sh.Name); other != "" {
			s.apiError(w, r, http.StatusConflict, "share_path_in_use", map[string]string{"name": other})
			return
		}
	}
	// Before the group sync below: it decides who counts as a member.
	open := s.openShares(ctx, content, existing.Name)

	// The folder of a share that Sambly didn't make keeps its owner and mode:
	// people may depend on them in ways smb.conf doesn't tell. A new, empty
	// folder is Sambly's. One that is away (an unplugged disk) is not new.
	sh.ByHand = !existing.Managed
	if _, err := os.Stat(sh.Path); moved && err == nil {
		sh.ByHand = sh.ByHand || len(samba.OverlappingShares(content, sh.Path, sh.Name)) > 0
	} else if moved {
		sh.ByHand = false
	}
	changes, _ := samba.ShareChanges(content, sh)
	newContent, ok := samba.ApplyUpdateShare(content, sh)
	if !ok {
		s.apiError(w, r, http.StatusNotFound, "share_not_found", nil)
		return
	}
	if synced := samba.SyncShareAudit(content, newContent, sh.Name); synced != newContent {
		newContent = synced
		changes = slices.DeleteFunc(changes, func(d samba.Directive) bool { return d.Key == "vfs objects" })
	}
	if !s.onlyThisShare(w, r, configPath, newContent, "share.updated", samba.ShareChange{Name: sh.Name, Set: changes}) {
		return
	}
	root, undo, ok := samba.ShareRoot{Untouched: true}, func() {}, true
	if _, err := os.Stat(sh.Path); moved || err == nil {
		root, undo, ok = s.prepareShare(w, r, sh, "share.updated", false)
	}
	if !ok {
		return
	}

	// smbd loads a share's modules when a client opens it.
	sh.Reopen = len(open) > 0 && slices.ContainsFunc(changes, func(d samba.Directive) bool {
		return d.Key == "vfs objects" || d.Key == "veto files" || d.Key == "full_audit:success"
	})
	if !s.finishShareWrite(w, r, configPath, newContent, "share.updated", sh.Name, sh, http.StatusOK, root.Untouched) {
		undo()
		return
	}
	s.closeShrunk(ctx, open, content, newContent, sessionFrom(ctx).Username, clientIP(r, s.cfg.Server.TrustedProxies))
}

func (s *Server) handleDeleteShare(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)
	name := files.DecodeName(r.PathValue("name"))

	s.shareConfMu.Lock()
	defer s.shareConfMu.Unlock()

	configPath := s.shareConfigPath(r)
	content, err := samba.ReadShareConfig(configPath)
	if err != nil {
		s.logger.ErrorContext(ctx, "reading smb.conf", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	newContent, ok := samba.ApplyDeleteShare(content, name)
	if !ok {
		s.apiError(w, r, http.StatusNotFound, "share_not_found", nil)
		return
	}

	if !s.onlyThisShare(w, r, configPath, newContent, "share.deleted", samba.ShareChange{Name: name, Gone: true}) {
		return
	}
	result, applyErr := samba.WriteShareConfig(ctx, configPath, newContent)
	if applyErr != nil {
		s.logger.ErrorContext(ctx, "deleting share", "name", name, "error", applyErr)
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "share.deleted", Target: name,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: applyErr.Error()})
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	if !result.OK {
		detail := strings.Join(result.Errors, "; ")
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "share.deleted", Target: name,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})
		s.apiError(w, r, http.StatusUnprocessableEntity, "config_invalid", map[string]string{"detail": detail})
		return
	}

	// Best-effort: the share is already gone from smb.conf at this point,
	// so a failure here doesn't undo that or fail the request -- it just
	// leaves an orphaned group behind, logged for a manual cleanup, same
	// as every other pre-existing orphan. The backing directory is
	// deliberately never touched here (see docs/SECURITY.md) -- only the
	// group's lifecycle is tied to the share's.
	if err := samba.DeleteShareGroup(ctx, name); err != nil {
		s.logger.ErrorContext(ctx, "deleting share ownership group", "share", name, "error", err)
	}

	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "share.deleted", Target: name,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: reloadDetail(result)})
	s.killShareSessions(ctx, name, sess.Username, ip)
	writeJSON(w, http.StatusOK, s.withReloadWarning(r, result, map[string]any{"name": name, "deleted": true}))
}

func (s *Server) handleSetShareEnabled(enabled bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		sess := sessionFrom(ctx)
		ip := clientIP(r, s.cfg.Server.TrustedProxies)
		name := files.DecodeName(r.PathValue("name"))

		s.shareConfMu.Lock()
		defer s.shareConfMu.Unlock()

		configPath := s.shareConfigPath(r)
		content, err := samba.ReadShareConfig(configPath)
		if err != nil {
			s.logger.ErrorContext(ctx, "reading smb.conf", "error", err)
			s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
			return
		}
		sh, exists := samba.FindShare(content, name)
		if !exists {
			s.apiError(w, r, http.StatusNotFound, "share_not_found", nil)
			return
		}
		sh.Enabled = enabled

		// Only this one line: the share may hold settings Sambly has no
		// field for.
		newContent, ok := samba.ApplySetShareEnabled(content, name, enabled)
		if !ok {
			s.apiError(w, r, http.StatusNotFound, "share_not_found", nil)
			return
		}

		action := "share.enabled"
		if !enabled {
			action = "share.disabled"
		}
		if !s.onlyThisShare(w, r, configPath, newContent, action, samba.ShareChange{Name: name, On: enabled, Off: !enabled}) {
			return
		}
		if s.finishShareWrite(w, r, configPath, newContent, action, sh.Name, sh, http.StatusOK, false) && !enabled {
			// Disabling only stops *new* connection attempts -- reloading
			// smbd's config doesn't touch a tree-connect a client already
			// has open, so someone mid-transfer on this share keeps going
			// indefinitely otherwise. Same gap, and same fix, as disabling
			// a user (killUserSessions) -- see docs/SECURITY.md.
			s.killShareSessions(ctx, sh.Name, sess.Username, ip)
		}
	}
}

// openShare is one live connection to a share, and the access its users had.
type openShare struct {
	service, pid string
	users        map[string]samba.AccessLevel // several can be signed in on one connection
}

// openShares lists the connections to shares in content, or only to the one
// called only. Take it before a change: that also changes who is in which
// group. Empty if smbstatus can't say.
func (s *Server) openShares(ctx context.Context, content, only string) []openShare {
	st, err := samba.GetSmbStatus(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "smbstatus before a change", "error", err)
		return nil
	}
	usersOf := map[string][]string{}
	for _, sess := range st.Sessions {
		usersOf[sess.PID] = append(usersOf[sess.PID], sess.Username)
		if sess.ID != "" {
			usersOf["id "+sess.ID] = []string{sess.Username}
		}
	}
	var out []openShare
	for _, c := range st.Connections {
		sh, ok := samba.FindShare(content, c.Service)
		if !ok || only != "" && !strings.EqualFold(c.Service, only) {
			continue
		}
		o := openShare{service: c.Service, pid: c.PID, users: map[string]samba.AccessLevel{}}
		users := usersOf["id "+c.SessionID]
		if users == nil {
			users = usersOf[c.PID]
		}
		for _, u := range users {
			o.users[u] = samba.Access(ctx, sh, u)
		}
		out = append(out, o)
	}
	return out
}

// closeShrunk closes the connections of everyone who has less access in
// content, the new smb.conf, than when before was taken, or another folder.
// smbd checks only when a client opens a share.
func (s *Server) closeShrunk(ctx context.Context, before []openShare, old, content, actor, ip string) {
	for _, o := range before {
		was, _ := samba.FindShare(old, o.service)
		now, there := samba.FindShare(content, o.service)
		closeIt := !there || samba.CleanSharePath(was.Path) != samba.CleanSharePath(now.Path)
		for user, level := range o.users {
			closeIt = closeIt || samba.Access(ctx, now, user) < level
		}
		if closeIt {
			s.closeShareConnection(ctx, o.pid, o.service, actor, ip)
		}
	}
}

// killShareSessions force-closes every live connection to shareName, which
// is already gone from smb.conf or disabled there, so it can't be opened
// again. Best-effort: a failure here is logged, not fatal to the request.
func (s *Server) killShareSessions(ctx context.Context, shareName, actor, ip string) {
	st, err := samba.GetSmbStatus(ctx)
	if err != nil {
		s.logger.ErrorContext(ctx, "smbstatus while closing share", "share", shareName, "error", err)
		return
	}
	for _, c := range st.Connections {
		if strings.EqualFold(c.Service, shareName) {
			s.closeShareConnection(ctx, c.PID, c.Service, actor, ip)
		}
	}
}

func (s *Server) closeShareConnection(ctx context.Context, pid, service, actor, ip string) {
	result, detail := audit.ResultOK, "pid="+pid+" share="+service
	if err := samba.CloseShare(ctx, pid, service); err != nil {
		result, detail = audit.ResultError, err.Error()
		s.logger.ErrorContext(ctx, "closing share connection", "share", service, "pid", pid, "error", err)
	}
	s.audit.Log(ctx, audit.Entry{Actor: actor, Action: "session.disconnected", Target: service,
		Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})
}

func reloadDetail(result *samba.TestparmResult) string {
	if result.ReloadError == "" {
		return ""
	}
	return "saved, but smbd did not reload: " + result.ReloadError
}

// withReloadWarning adds a "warning" the UI shows when smb.conf was saved
// but smbd isn't using it yet.
func (s *Server) withReloadWarning(r *http.Request, result *samba.TestparmResult, body map[string]any) map[string]any {
	if result.ReloadError != "" {
		s.logger.WarnContext(r.Context(), "smb.conf saved but smbd did not reload", "error", result.ReloadError)
		body["warning"] = s.i18n.T(s.resolveLocale(r), "errors.reload_failed", nil)
	}
	return body
}

// onlyThisShare asks Samba itself, before anything is changed, whether the new
// smb.conf does what is meant and nothing else, and answers with an error if
// not.
func (s *Server) onlyThisShare(w http.ResponseWriter, r *http.Request, configPath, newContent, action string, c samba.ShareChange) bool {
	ctx := r.Context()
	others, noEffect, result, err := samba.SideEffects(ctx, configPath, samba.ApplySignature(newContent), c)
	status, code, args, detail := 0, "", map[string]string(nil), ""
	switch {
	case err != nil:
		s.logger.ErrorContext(ctx, "checking the new smb.conf", "share", c.Name, "error", err)
		status, code, detail = http.StatusServiceUnavailable, "samba_unavailable", err.Error()
	case !result.OK:
		detail = strings.Join(result.Errors, "; ")
		status, code, args = http.StatusUnprocessableEntity, "config_invalid", map[string]string{"detail": detail}
	case len(others) > 0:
		detail = "would also change: " + strings.Join(others, ", ")
		status, code, args = http.StatusConflict, "conf_side_effect", map[string]string{"names": files.EncodeName(strings.Join(others, ", "))}
	case noEffect:
		detail = "Samba would not use the change"
		status, code = http.StatusConflict, "conf_no_effect"
	default:
		return true
	}
	s.audit.Log(ctx, audit.Entry{Actor: sessionFrom(ctx).Username, Action: action, Target: c.Name, Result: audit.ResultError,
		IP: clientIP(r, s.cfg.Server.TrustedProxies), RequestID: requestIDFrom(ctx), Detail: detail})
	s.apiError(w, r, status, code, args)
	return false
}

// finishShareWrite runs the shared tail of every mutating handler above:
// commit via samba.WriteShareConfig (testparm -> backup -> replace ->
// reload), audit the outcome, and respond with successStatus (201 for a
// create, 200 for everything else -- docs/API.md). Returns whether the
// write actually succeeded, for the rare caller (handleSetShareEnabled)
// that needs to run a further step only when it did.
func (s *Server) finishShareWrite(w http.ResponseWriter, r *http.Request, configPath, newContent, action, name string, sh samba.Share, successStatus int, rootUntouched bool) bool {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	result, err := samba.WriteShareConfig(ctx, configPath, newContent)
	if err != nil {
		s.logger.ErrorContext(ctx, "writing smb.conf", "share", name, "error", err)
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: action, Target: name,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return false
	}
	if !result.OK {
		detail := strings.Join(result.Errors, "; ")
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: action, Target: name,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})
		s.apiError(w, r, http.StatusUnprocessableEntity, "config_invalid", map[string]string{"detail": detail})
		return false
	}

	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: action, Target: name,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: reloadDetail(result)})
	// As it is in the file now, with the version the next edit has to name.
	reopen := sh.Reopen
	if saved, ok := samba.FindShare(newContent, name); ok {
		sh = saved
	}
	body := shareJSON(sh, diskUsagePercent(sh.Path))
	body["reopen"] = reopen
	body["inside"] = files.EncodeName(samba.ShareAround(newContent, sh.Path, sh.Name))
	body["root_untouched"] = rootUntouched
	writeJSON(w, successStatus, s.withReloadWarning(r, result, body))
	return true
}
