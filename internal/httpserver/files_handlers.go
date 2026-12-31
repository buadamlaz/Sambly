package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/buadamlaz/sambly/internal/audit"
	"github.com/buadamlaz/sambly/internal/files"
	"github.com/buadamlaz/sambly/internal/samba"
)

// filesErrors maps internal/files' sentinel errors to Sambly's stable API
// error codes.
var filesErrors = map[error]struct {
	status int
	code   string
}{
	files.ErrNotAllowed:       {http.StatusForbidden, "path_not_allowed"},
	files.ErrNotFound:         {http.StatusNotFound, "not_found"},
	files.ErrIsSymlink:        {http.StatusForbidden, "symlink_not_allowed"},
	files.ErrExists:           {http.StatusConflict, "path_exists"},
	files.ErrNotDir:           {http.StatusBadRequest, "path_not_directory"},
	files.ErrIsDir:            {http.StatusBadRequest, "path_is_directory"},
	files.ErrInvalidName:      {http.StatusBadRequest, "invalid_name"},
	files.ErrInvalidPath:      {http.StatusBadRequest, "validation_error"},
	files.ErrNotRegular:       {http.StatusBadRequest, "not_a_regular_file"},
	files.ErrIntoSelf:         {http.StatusBadRequest, "into_itself"},
	files.ErrNotZip:           {http.StatusBadRequest, "not_a_zip_archive"},
	files.ErrArchiveUnsafe:    {http.StatusBadRequest, "archive_path_unsafe"},
	files.ErrArchiveBad:       {http.StatusBadRequest, "archive_damaged"},
	files.ErrArchiveEncrypted: {http.StatusBadRequest, "archive_encrypted"},
	files.ErrArchiveTooBig:    {http.StatusRequestEntityTooLarge, "archive_too_big"},
	files.ErrInvalidMode:      {http.StatusBadRequest, "invalid_mode"},
	files.ErrInvalidOwner:     {http.StatusBadRequest, "invalid_owner"},
	files.ErrWorldWritable:    {http.StatusBadRequest, "world_writable_refused"},
	files.ErrNotText:          {http.StatusBadRequest, "not_a_text_file"},
	files.ErrTooLarge:         {http.StatusRequestEntityTooLarge, "file_too_large_to_edit"},
	files.ErrChanged:          {http.StatusConflict, "file_changed"},
	files.ErrEncoding:         {http.StatusBadRequest, "encoding_unsupported"},
}

// filesErrorCode is the status and code for err. Anything unrecognized is
// logged and reported generically -- a filesystem call can fail in ways
// this package never anticipated, and none of those should ever leak raw OS
// error text to the client.
func (s *Server) filesErrorCode(ctx context.Context, err error) (int, string) {
	if c, ok := filesErrors[err]; ok {
		return c.status, c.code
	}
	if files.IsDiskFull(err) {
		return http.StatusInsufficientStorage, "disk_full"
	}
	if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EROFS) {
		return http.StatusForbidden, "file_protected"
	}
	if errors.Is(err, syscall.ELOOP) || strings.Contains(err.Error(), "path escapes from parent") {
		return http.StatusForbidden, "symlink_not_allowed"
	}
	s.logger.ErrorContext(ctx, "file operation failed", "error", err)
	return http.StatusInternalServerError, "internal_error"
}

func (s *Server) filesError(w http.ResponseWriter, r *http.Request, err error) {
	status, code := s.filesErrorCode(r.Context(), err)
	s.apiError(w, r, status, code, nil)
}

// shareNameByPath reads the live smb.conf once and returns a lookup of
// cleaned share path -> share name, so a listing can badge any entry that
// is itself an existing share's root -- purely informational, this never
// grants or restricts anything (Sambly filesystem access and Samba share
// access are separate boundaries.
func (s *Server) shareNameByPath(r *http.Request) map[string]string {
	out := map[string]string{}
	content, err := samba.ReadShareConfig(s.shareConfigPath(r))
	if err != nil {
		return out
	}
	for _, sh := range samba.ListShares(content) {
		out[filepath.Clean(sh.Path)] = sh.Name
	}
	return out
}

// entryJSON always carries the entry's full path -- never just its name --
// so the frontend never has to reconstruct one itself (the virtual root's
// own entries in particular can't be reconstructed from a bare name: an
// allowed dir like "/mnt/storage" only shows "storage" as its name).
func entryJSON(e files.Entry, path, shareName string) map[string]any {
	var size any = e.Size
	if e.IsDir {
		size = nil
	}
	return map[string]any{
		"name": files.EncodeName(e.Name), "path": files.EncodeName(path), "is_dir": e.IsDir, "is_link": e.IsLink,
		"size": size, "modified_at": e.ModTime.UTC().Format(time.RFC3339),
		"mode": e.Mode, "owner": e.Owner, "share_name": shareName,
	}
}

// parentOf reports what "up" from dir should mean: the list at "/"
// once dir is itself one of the configured allowed directories, otherwise
// dir's real parent.
func parentOf(dir string, allowedDirs []string) string {
	clean := filepath.Clean(dir)
	for _, d := range allowedDirs {
		if clean == filepath.Clean(d) {
			return "/"
		}
	}
	return filepath.ToSlash(filepath.Dir(clean))
}

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Query().Get("path")
	allowedDirs := s.cfg.Filesystem.AllowedDirs

	if reqPath == "" {
		reqPath = "/"
	}
	// "/" is only a list of the allowed directories, unless it is one itself.
	if reqPath == "/" && !s.cfg.Filesystem.WholeDisk() {
		shareByPath := s.shareNameByPath(r)
		out := make([]map[string]any, 0, len(allowedDirs))
		for _, d := range allowedDirs {
			clean := filepath.Clean(d)
			e := files.Entry{Name: filepath.Base(clean), IsDir: true}
			if info, err := os.Stat(clean); err == nil {
				e.ModTime = info.ModTime()
			}
			out = append(out, entryJSON(e, filepath.ToSlash(clean), shareByPath[clean]))
		}
		writeJSON(w, http.StatusOK, map[string]any{"path": "/", "parent": nil, "entries": out, "share_name": "", "is_list": true})
		return
	}

	entries, err := files.List(reqPath, allowedDirs)
	if err != nil {
		s.filesError(w, r, err)
		return
	}

	shareByPath := s.shareNameByPath(r)
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		child := filepath.Clean(filepath.Join(files.DecodeName(reqPath), e.Name))
		out = append(out, entryJSON(e, filepath.ToSlash(child), shareByPath[child]))
	}

	var parent any
	if filepath.Clean(reqPath) != "/" {
		parent = parentOf(reqPath, allowedDirs)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": reqPath, "parent": parent, "entries": out, "is_list": false,
		"share_name": shareByPath[filepath.Clean(files.DecodeName(reqPath))],
	})
}

func (s *Server) handleStatFile(w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Query().Get("path")
	e, err := files.Stat(reqPath, s.cfg.Filesystem.AllowedDirs)
	if err != nil {
		s.filesError(w, r, err)
		return
	}
	shareByPath := s.shareNameByPath(r)
	clean := filepath.Clean(files.DecodeName(reqPath))
	out := entryJSON(e, filepath.ToSlash(clean), shareByPath[clean])
	out["system_dir"] = samba.SystemDir(filepath.ToSlash(clean))
	writeJSON(w, http.StatusOK, out)
}

type mkdirRequest struct {
	Dir  string `json:"dir"`
	Name string `json:"name"`
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req mkdirRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	target := filepath.ToSlash(filepath.Join(req.Dir, req.Name))
	if err := files.Mkdir(req.Dir, req.Name, s.cfg.Filesystem.AllowedDirs); err != nil {
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.mkdir", Target: target,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.filesError(w, r, err)
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.mkdir", Target: target,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx)})
	writeJSON(w, http.StatusCreated, map[string]any{"path": target})
}

type touchRequest struct {
	Dir  string `json:"dir"`
	Name string `json:"name"`
}

func (s *Server) handleTouch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req touchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	target := filepath.ToSlash(filepath.Join(req.Dir, req.Name))
	if err := files.Touch(req.Dir, req.Name, s.cfg.Filesystem.AllowedDirs); err != nil {
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.created", Target: target,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.filesError(w, r, err)
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.created", Target: target,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx)})
	writeJSON(w, http.StatusCreated, map[string]any{"path": target})
}

type renameRequest struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req renameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	target := filepath.ToSlash(filepath.Join(filepath.Dir(req.Path), req.Name))
	if err := files.Rename(req.Path, req.Name, s.cfg.Filesystem.AllowedDirs); err != nil {
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.renamed", Target: req.Path,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.filesError(w, r, err)
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.renamed", Target: req.Path,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: "-> " + target})
	writeJSON(w, http.StatusOK, map[string]any{"path": target})
}

type copyMoveRequest struct {
	Src    string `json:"src"`
	DstDir string `json:"dst_dir"`
	// Name overrides the destination's base name, currently only honored
	// by Copy -- the file browser's own fallback when a paste's usual
	// name (src's own base name) would collide, most commonly a paste
	// into src's own directory. Move always keeps src's base name.
	Name string `json:"name"`
}

func (s *Server) handleCopy(w http.ResponseWriter, r *http.Request) {
	allowLongRun(w)
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req copyMoveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	name := req.Name
	if name == "" {
		name = filepath.Base(req.Src)
	}
	target := filepath.ToSlash(filepath.Join(req.DstDir, name))
	if err := files.Copy(req.Src, req.DstDir, req.Name, s.cfg.Filesystem.AllowedDirs); err != nil {
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.copied", Target: req.Src,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.filesError(w, r, err)
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.copied", Target: req.Src,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: "-> " + target})
	writeJSON(w, http.StatusOK, map[string]any{"path": target})
}
func (s *Server) handleMove(w http.ResponseWriter, r *http.Request) {
	s.copyOrMove(w, r, "file.moved", files.Move)
}
func (s *Server) copyOrMove(w http.ResponseWriter, r *http.Request, action string, op func(string, string, []string) error) {
	allowLongRun(w)
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req copyMoveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	target := filepath.ToSlash(filepath.Join(req.DstDir, filepath.Base(req.Src)))
	if err := op(req.Src, req.DstDir, s.cfg.Filesystem.AllowedDirs); err != nil {
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: action, Target: req.Src,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.filesError(w, r, err)
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: action, Target: req.Src,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: "-> " + target})
	writeJSON(w, http.StatusOK, map[string]any{"path": target})
}

type deleteRequest struct {
	Paths []string `json:"paths"`
}

func (s *Server) handleDeleteFiles(w http.ResponseWriter, r *http.Request) {
	allowLongRun(w)
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req deleteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Paths) == 0 {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	deleted := make([]string, 0, len(req.Paths))
	type failure struct {
		Path string `json:"path"`
		Code string `json:"code"`
	}
	failed := make([]failure, 0)
	for _, p := range req.Paths {
		if err := files.Delete(p, s.cfg.Filesystem.AllowedDirs); err != nil {
			_, code := s.filesErrorCode(ctx, err)
			failed = append(failed, failure{Path: p, Code: code})
			s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.deleted", Target: p,
				Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
			continue
		}
		deleted = append(deleted, p)
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.deleted", Target: p,
			Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted, "failed": failed})
}

type permissionsRequest struct {
	Paths []string `json:"paths"`
	Mode  string   `json:"mode"`
	Owner string   `json:"owner"`
}

// handleSetPermissions is the file browser's per-file/directory
// permissions modal -- distinct from the share-root chmod the share
// wizard's own Permissions step sets (internal/samba/smbconf.go). A
// directory's mode (and owner, if given) applies recursively to every
// descendant; see files.SetPermissions for the symlink and
// world-writable boundaries.
func (s *Server) handleSetPermissions(w http.ResponseWriter, r *http.Request) {
	allowLongRun(w)
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req permissionsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Paths) == 0 || req.Mode == "" {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	updated := make([]string, 0, len(req.Paths))
	type failure struct {
		Path string `json:"path"`
		Code string `json:"code"`
	}
	failed := make([]failure, 0)
	for _, p := range req.Paths {
		if err := files.SetPermissions(p, req.Mode, req.Owner, s.cfg.Filesystem.AllowedDirs); err != nil {
			_, code := s.filesErrorCode(ctx, err)
			failed = append(failed, failure{Path: p, Code: code})
			s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.permissions_changed", Target: p,
				Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
			continue
		}
		updated = append(updated, p)
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.permissions_changed", Target: p,
			Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: req.Mode})
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": updated, "failed": failed})
}

type compressRequest struct {
	Paths []string `json:"paths"`
	Dir   string   `json:"dir"`
	Name  string   `json:"name"`
}

func (s *Server) handleCompress(w http.ResponseWriter, r *http.Request) {
	allowLongRun(w)
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req compressRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Paths) == 0 || req.Name == "" {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	target := filepath.ToSlash(filepath.Join(req.Dir, req.Name))
	if err := files.Compress(req.Paths, req.Dir, req.Name, s.cfg.Filesystem.AllowedDirs); err != nil {
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.compressed", Target: target,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.filesError(w, r, err)
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.compressed", Target: target,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: strconv.Itoa(len(req.Paths)) + " source(s)"})
	writeJSON(w, http.StatusCreated, map[string]any{"path": target})
}

type extractRequest struct {
	Path    string            `json:"path"`
	Renames map[string]string `json:"renames"`
}

// handleExtract always extracts into the archive's own directory ("extract
// here", no destination to choose) -- keeping this a single-click action
// from the file browser's context menu rather than a form. A top-level
// name collision with no entry in Renames comes back as a 409 with a
// "conflicts" array (the colliding names) instead of a hard failure --
// the frontend retries with an auto-suffixed "(copy)"/"(copy 2)" name for
// each one, the same collision-avoidance loop Paste already uses for
// Copy, rather than a dead end.
func (s *Server) handleExtract(w http.ResponseWriter, r *http.Request) {
	allowLongRun(w)
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	var req extractRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	target := filepath.ToSlash(filepath.Dir(req.Path))
	conflicts, err := files.Extract(req.Path, req.Renames, s.cfg.Filesystem.AllowedDirs)
	if err != nil {
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.extracted", Target: req.Path,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.filesError(w, r, err)
		return
	}
	if len(conflicts) > 0 {
		locale := s.resolveLocale(r)
		writeJSON(w, http.StatusConflict, map[string]any{
			"code": "archive_top_level_exists", "message": s.i18n.T(locale, "errors.archive_top_level_exists", nil),
			"request_id": requestIDFrom(ctx), "conflicts": conflicts,
		})
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.extracted", Target: req.Path,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx), Detail: "-> " + target})
	writeJSON(w, http.StatusCreated, map[string]any{"path": target})
}

// handleReadFile loads a file's content for the file browser's built-in
// text editor. Whether the file is even text at all is decided purely by
// content (a NUL byte in the first few KB, the same heuristic git uses),
// never by extension -- a ".ts" TypeScript source and a ".ts" video
// container share an extension but only a content check tells them apart.
func (s *Server) handleReadFile(w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Query().Get("path")
	f, err := files.ReadText(reqPath, s.cfg.Filesystem.AllowedDirs)
	if err != nil {
		s.filesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": reqPath, "content": f.Content, "size": f.Size, "mode": f.Mode, "writable": f.Writable,
		"encoding": f.Encoding, "hash": f.Hash,
	})
}

type writeFileRequest struct {
	Path    string  `json:"path"`
	Content *string `json:"content"`
	// Hash is what the read endpoint returned; when given, a file changed
	// since then is refused (file_changed) instead of overwritten.
	Hash string `json:"hash"`
}

func (s *Server) handleWriteFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)

	// A defensive outer cap on the whole request body, well above
	// MaxEditableSize to allow for JSON escaping overhead -- the precise
	// file_too_large_to_edit error still comes from WriteText's own
	// content-length check below; this just stops a wildly oversized
	// request from being decoded into memory at all.
	r.Body = http.MaxBytesReader(w, r.Body, files.MaxEditableSize*3)

	var req writeFileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Path == "" || req.Content == nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}
	hash, err := files.WriteText(req.Path, *req.Content, req.Hash, s.cfg.Filesystem.AllowedDirs)
	if err != nil {
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.edited", Target: req.Path,
			Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
		s.filesError(w, r, err)
		return
	}
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.edited", Target: req.Path,
		Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx)})
	writeJSON(w, http.StatusOK, map[string]any{"path": req.Path, "hash": hash})
}

// handleUploadFile accepts one or more files under the "files" multipart
// field, writing each straight to where it belongs: spooling them first
// would need the space twice, the first time in /tmp, which is often small.
//
// A folder upload) is the same with a relative path
// ("sub/dir/name.ext") per file. That path cannot travel in the part's own
// filename: RFC 7578 forbids directories there, and Part.FileName strips
// them. So a "paths" value, one per file in the same order, has to come
// before the file it belongs to; without one the bare filename is used.
func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess := sessionFrom(ctx)
	ip := clientIP(r, s.cfg.Server.TrustedProxies)
	dir := r.URL.Query().Get("dir")
	overwrite := r.URL.Query().Get("overwrite") == "1"

	maxBytes := int64(s.cfg.Filesystem.MaxUploadMB) * 1024 * 1024
	if r.ContentLength > maxBytes {
		s.apiError(w, r, http.StatusRequestEntityTooLarge, "upload_too_large", nil)
		return
	}
	r.Body = longUpload(w, http.MaxBytesReader(w, r.Body, maxBytes))
	// bodyError answers for a request that can't be read to its end.
	bodyError := func(err error) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.apiError(w, r, http.StatusRequestEntityTooLarge, "upload_too_large", nil)
			return
		}
		s.apiError(w, r, http.StatusBadRequest, "upload_interrupted", nil)
	}
	mr, err := r.MultipartReader()
	if err != nil {
		s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
		return
	}

	type failure struct {
		Name string `json:"name"`
		Code string `json:"code"`
	}
	uploaded, failed := []string{}, []failure{}
	var paths []string
	pathBytes := 0
	for n := 0; ; {
		part, err := mr.NextPart()
		if err == io.EOF {
			if n == 0 {
				s.apiError(w, r, http.StatusBadRequest, "validation_error", nil)
				return
			}
			break
		}
		if err != nil {
			bodyError(err)
			return
		}
		if part.FormName() == "paths" {
			v, err := io.ReadAll(io.LimitReader(part, 8<<10))
			if err != nil {
				bodyError(err)
				return
			}
			if pathBytes += len(v); pathBytes > 16<<20 {
				s.apiError(w, r, http.StatusRequestEntityTooLarge, "upload_too_large", nil)
				return
			}
			paths = append(paths, string(v))
			continue
		}
		if part.FormName() != "files" {
			continue
		}
		rel := filepath.ToSlash(part.FileName())
		if n < len(paths) && paths[n] != "" {
			rel = filepath.ToSlash(paths[n])
		}
		n++
		sub, name := "", rel
		if i := lastSlash(rel); i >= 0 {
			sub, name = rel[:i], rel[i+1:]
		}
		full := filepath.ToSlash(filepath.Join(dir, rel))
		body := &bodyReader{r: part}
		targetDir, err := files.ResolveUploadDir(dir, sub, s.cfg.Filesystem.AllowedDirs)
		if err == nil {
			err = files.WriteUpload(targetDir, name, body, overwrite, s.cfg.Filesystem.AllowedDirs)
		}
		if err != nil {
			s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.uploaded", Target: full,
				Result: audit.ResultError, IP: ip, RequestID: requestIDFrom(ctx), Detail: err.Error()})
			if body.err != nil {
				bodyError(body.err)
				return
			}
			_, code := s.filesErrorCode(ctx, err)
			failed = append(failed, failure{Name: rel, Code: code})
			continue // NextPart skips what is left of this one
		}
		uploaded = append(uploaded, full)
		s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.uploaded", Target: full,
			Result: audit.ResultOK, IP: ip, RequestID: requestIDFrom(ctx)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"uploaded": uploaded, "failed": failed})
}

// bodyReader remembers a failure to read, to tell a broken upload from a
// file that couldn't be written.
type bodyReader struct {
	r   io.Reader
	err error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}

func lastSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' {
			return i
		}
	}
	return -1
}

func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	reqPath := r.URL.Query().Get("path")
	f, info, err := files.OpenForDownload(reqPath, s.cfg.Filesystem.AllowedDirs)
	if err != nil {
		s.filesError(w, r, err)
		return
	}
	defer f.Close()

	ctx := r.Context()
	sess := sessionFrom(ctx)
	s.audit.Log(ctx, audit.Entry{Actor: sess.Username, Action: "file.downloaded", Target: reqPath,
		Result: audit.ResultOK, IP: clientIP(r, s.cfg.Server.TrustedProxies), RequestID: requestIDFrom(ctx)})

	name := filepath.Base(reqPath)
	// Quotes and encodes as needed; browsers show the real (UTF-8) name.
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(longDownload(w), r, name, info.ModTime(), f)
}
