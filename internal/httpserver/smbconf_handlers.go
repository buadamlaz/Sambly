package httpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/files"
	"github.com/buadamlaz/sambly/internal/samba"
)

// confChangeActions are every audit action that can change smb.conf's
// content -- used to label "modified by" on the raw-file editor, which has
// no per-file audit trail of its own the way a share does.
var confChangeActions = []string{
	"share.created", "share.updated", "share.deleted", "share.enabled", "share.disabled",
	"conf.applied", "conf.restored", "global_config.updated",
}

// confHash identifies one exact version of smb.conf, so an editor can't
// overwrite a newer one it has never seen.
func confHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// handleGetConf returns the raw content of the running smb.conf plus
// enough metadata for the editor's toolbar: line/
// section counts and, best-effort, when and by whom it was last changed
// through Sambly.
func (s *Server) handleGetConf(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	conf := samba.FindConf(ctx, s.cfg.Samba.ConfigPath)
	configPath := conf.Path
	content, err := samba.ReadShareConfig(configPath)
	if err != nil {
		s.logger.ErrorContext(ctx, "reading smb.conf", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	resp := map[string]any{
		"content":       files.EncodeName(content),
		"hash":          confHash(content),
		"path":          configPath,
		"other_path":    conf.Other, // smbd uses this one instead
		"exists":        false,
		"line_count":    strings.Count(content, "\n") + 1,
		"section_count": samba.CountSections(content),
		"modified_at":   nil,
		"modified_by":   "",
	}
	if info, err := os.Stat(configPath); err == nil {
		resp["exists"] = true
		resp["modified_at"] = info.ModTime().UTC().Format(time.RFC3339)
	}
	if rec, ok, err := s.audit.LastForActions(ctx, confChangeActions); err == nil && ok {
		resp["modified_by"] = rec.Actor
	}
	writeJSON(w, http.StatusOK, resp)
}

type confContentRequest struct {
	Content *string `json:"content"`
	// Hash is the version being edited, as GET returned it. When given, a
	// file that has changed since is not overwritten.
	Hash string `json:"hash"`
}

// confContent decodes an editor request. A byte that isn't UTF-8 (a share
// path in an old encoding) travels as a placeholder both ways, see
// files.EncodeName: opening and saving must not change it.
func confContent(r *http.Request) (confContentRequest, bool) {
	var req confContentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Content == nil {
		return req, false
	}
	*req.Content = files.DecodeName(*req.Content)
	return req, true
}

// handleValidateConf runs `testparm -s` against arbitrary editor content
// -- not necessarily what's on disk yet -- without ever touching the real
// file, mirroring the design's "Validate (testparm)" button.
func (s *Server) handleValidateConf(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	req, ok := confContent(r)
	if !ok {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	result, err := s.testparmAgainst(ctx, s.shareConfigPath(r), *req.Content)
	if err != nil {
		s.logger.ErrorContext(ctx, "validating smb.conf", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       result.OK,
		"shares":   len(samba.ListShares(*req.Content)),
		"errors":   nonNilStrings(result.Errors),
		"warnings": nonNilStrings(result.Warnings),
	})
}

// handleCleanConf returns the editor's content without comments. It writes
// nothing: the result goes back into the editor, to be looked at and
// applied like any other edit.
func (s *Server) handleCleanConf(w http.ResponseWriter, r *http.Request) {
	req, ok := confContent(r)
	if !ok {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"content": files.EncodeName(samba.CleanComments(*req.Content))})
}

// testparmAgainst validates content by writing it to a throwaway temp file
// in the same directory as the real config -- never the real path itself
// -- so "Validate" always reflects exactly what's in the editor, dirty or
// not, without ever touching the config Samba is actually running on.
func (s *Server) testparmAgainst(ctx context.Context, configPath, content string) (*samba.TestparmResult, error) {
	dir := filepath.Dir(configPath)

	tmp, err := os.CreateTemp(dir, ".sambly-smbconf-validate-*")
	if err != nil {
		return nil, err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}

	return samba.Testparm(ctx, tmpPath)
}

func (s *Server) handleApplyConf(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	req, ok := confContent(r)
	if !ok {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	s.shareConfMu.Lock()
	defer s.shareConfMu.Unlock()

	if samba.CountSections(*req.Content) == 0 {
		s.apiError(w, r, http.StatusBadRequest, "conf_empty", nil)
		return
	}
	configPath := s.shareConfigPath(r)
	current, readErr := samba.ReadShareConfig(configPath)
	if req.Hash != "" {
		if err := readErr; err != nil {
			s.logger.ErrorContext(ctx, "reading smb.conf", "error", err)
			s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
			return
		}
		if confHash(current) != req.Hash {
			s.apiError(w, r, http.StatusConflict, "conf_changed", nil)
			return
		}
	}
	written := samba.ApplySignature(*req.Content)
	open := s.openShares(ctx, current, "")
	result, err := samba.WriteShareConfig(ctx, configPath, written)
	if err != nil {
		s.logger.ErrorContext(ctx, "applying smb.conf", "error", err)
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "conf.applied", Target: configPath,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	if !result.OK {
		detail := strings.Join(result.Errors, "; ")
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "conf.applied", Target: configPath,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})
		s.apiError(w, r, http.StatusUnprocessableEntity, "config_invalid", map[string]string{"detail": detail})
		return
	}

	if readErr == nil {
		s.noteConfChange(ctx, current, written)
	}
	broken := s.repairShares(ctx, written)
	s.closeShrunk(ctx, open, current, written, sess.Username, ip)
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "conf.applied", Target: configPath,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: reloadDetail(result)})
	writeJSON(w, http.StatusOK, s.withReloadWarning(r, result, map[string]any{
		"ok": true, "shares": len(samba.ListShares(written)), "content": files.EncodeName(written), "hash": confHash(written),
		"errors": []string{}, "warnings": append(nonNilStrings(result.Warnings), s.repairWarnings(r, broken)...),
	}))
}

type confBackup struct {
	Name string `json:"name"`
	When string `json:"when"`
	Size int64  `json:"size"`
}

func (s *Server) listConfBackups(configPath string) ([]confBackup, error) {
	matches, err := filepath.Glob(samba.BackupGlobPattern(configPath))
	if err != nil {
		return nil, err
	}
	type stated struct {
		path string
		info os.FileInfo
	}
	items := make([]stated, 0, len(matches))
	for _, m := range matches {
		info, err := os.Stat(m)
		if err != nil {
			continue
		}
		items = append(items, stated{path: m, info: info})
	}
	// Sort by real mtime, not by name -- the name (WriteShareConfig's
	// newBackupPath) no longer carries a date, only a time-of-day, so a
	// lexical sort would get midnight-straddling backups backwards.
	sort.Slice(items, func(i, j int) bool { return items[i].info.ModTime().After(items[j].info.ModTime()) })
	out := make([]confBackup, 0, len(items))
	for _, it := range items {
		out = append(out, confBackup{Name: filepath.Base(it.path), When: it.info.ModTime().UTC().Format(time.RFC3339), Size: it.info.Size()})
	}
	return out, nil
}

func (s *Server) handleListConfBackups(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out, err := s.listConfBackups(s.shareConfigPath(r))
	if err != nil {
		s.logger.ErrorContext(ctx, "listing smb.conf backups", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"backups": out})
}

// handleCreateConfBackupNow snapshots the live smb.conf on demand --
// Settings > Logging's "Back up configuration now" -- independent of
// any config write, for an admin about to make a change by hand outside
// Sambly.
func (s *Server) handleCreateConfBackupNow(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	name, err := samba.CreateBackupNow(s.shareConfigPath(r))
	result, detail := audit.ResultOK, ""
	if err != nil {
		result, detail = audit.ResultError, err.Error()
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "config.backup.created", Target: name,
		Result: result, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})
	if err != nil {
		s.logger.ErrorContext(ctx, "creating smb.conf backup", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name})
}

// resolveBackupPath finds one of configPath's own Sambly-written backups
// by its exact base name -- never joined onto a path -- so a request can
// never be used to read or restore an arbitrary file. ok is false if
// name doesn't match anything actually on disk right now.
func resolveBackupPath(configPath, name string) (path string, ok bool, err error) {
	matches, err := filepath.Glob(samba.BackupGlobPattern(configPath))
	if err != nil {
		return "", false, err
	}
	for _, m := range matches {
		if filepath.Base(m) == name {
			return m, true, nil
		}
	}
	return "", false, nil
}

// handleDownloadConfBackup serves one backup's raw content as a file
// attachment -- Settings/SmbConfView's "Recent backups" panel, so an
// admin can inspect or archive a snapshot outside Sambly.
func (s *Server) handleDownloadConfBackup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := r.PathValue("name")

	backupPath, ok, err := resolveBackupPath(s.shareConfigPath(r), name)
	if err != nil {
		s.logger.ErrorContext(ctx, "listing smb.conf backups", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	if !ok {
		s.apiError(w, r, http.StatusNotFound, "not_found", nil)
		return
	}
	f, err := os.Open(backupPath)
	if err != nil {
		s.logger.ErrorContext(ctx, "opening smb.conf backup", "name", name, "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		s.logger.ErrorContext(ctx, "stat-ing smb.conf backup", "name", name, "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	sess := sessionFrom(ctx)
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "config.backup.downloaded", Target: name,
		Result: audit.ResultOK, IP: clientIP(r, s.cfg.Server.TrustedProxies), RequestID: requestIDFrom(ctx)})

	w.Header().Set("Content-Disposition", `attachment; filename="`+url.PathEscape(name)+`"`)
	http.ServeContent(longDownload(w), r, name, info.ModTime(), f)
}

// handleRestoreConfBackup rewrites smb.conf from a previously written
// Sambly backup, through the exact same safe-commit pipeline as every
// other config write (testparm -> new backup of the pre-restore state ->
// atomic replace -> smbd reload). The requested name is only ever accepted
// if it exactly matches one of this config's own backups actually present
// on disk -- never joined onto a path -- so it cannot be used to read or
// restore an arbitrary file.
func (s *Server) handleRestoreConfBackup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)
	name := r.PathValue("name")

	configPath := s.shareConfigPath(r)
	backupPath, ok, err := resolveBackupPath(configPath, name)
	if err != nil {
		s.logger.ErrorContext(ctx, "listing smb.conf backups", "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	if !ok {
		s.apiError(w, r, http.StatusNotFound, "not_found", nil)
		return
	}
	content, err := os.ReadFile(backupPath)
	if err != nil {
		s.logger.ErrorContext(ctx, "reading smb.conf backup", "name", name, "error", err)
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}

	s.shareConfMu.Lock()
	defer s.shareConfMu.Unlock()

	current, readErr := samba.ReadShareConfig(configPath)
	open := s.openShares(ctx, current, "")
	result, err := samba.WriteShareConfig(ctx, configPath, string(content))
	if err != nil {
		s.logger.ErrorContext(ctx, "restoring smb.conf backup", "name", name, "error", err)
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "conf.restored", Target: name,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.apiError(w, r, http.StatusServiceUnavailable, "samba_unavailable", nil)
		return
	}
	if !result.OK {
		detail := strings.Join(result.Errors, "; ")
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "conf.restored", Target: name,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: detail})
		s.apiError(w, r, http.StatusUnprocessableEntity, "config_invalid", map[string]string{"detail": detail})
		return
	}

	if readErr == nil {
		s.noteConfChange(ctx, current, string(content))
	}
	broken := s.repairShares(ctx, string(content))
	s.closeShrunk(ctx, open, current, string(content), sess.Username, ip)
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "conf.restored", Target: name,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: reloadDetail(result)})
	written := samba.ApplySignature(string(content))
	writeJSON(w, http.StatusOK, s.withReloadWarning(r, result, map[string]any{"ok": true, "content": files.EncodeName(written), "hash": confHash(written), "warnings": s.repairWarnings(r, broken)}))
}

// repairShares runs samba.RepairShares after a whole new smb.conf is in
// place, which stays in place whatever comes of it.
func (s *Server) repairShares(ctx context.Context, content string) []string {
	broken, err := samba.RepairShares(context.WithoutCancel(ctx), content, s.cfg.Filesystem.AllowedDirs)
	if err != nil {
		s.logger.ErrorContext(ctx, "repairing shares after a new smb.conf", "error", err)
	}
	return broken
}

func (s *Server) repairWarnings(r *http.Request, broken []string) []string {
	if len(broken) == 0 {
		return []string{}
	}
	return []string{s.i18n.T(s.resolveLocale(r), "errors.shares_not_repaired", map[string]string{"names": strings.Join(broken, ", ")})}
}
