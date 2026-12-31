// Package files implements Sambly's own filesystem access for the file
// browser -- a security boundary entirely separate from Samba's share
// permissions: "Samba share permissions and Sambly
// filesystem permissions are separate security boundaries"). Every
// operation here resolves and validates its path against
// config.Filesystem.AllowedDirs before touching disk; nothing in this
// package trusts a path merely because it looks like it starts with an
// allowed prefix.
package files

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	ErrNotAllowed  = errors.New("files: path is outside the allowed directories")
	ErrNotFound    = errors.New("files: no such file or directory")
	ErrIsSymlink   = errors.New("files: refusing to operate through a symlink")
	ErrExists      = errors.New("files: already exists")
	ErrNotDir      = errors.New("files: not a directory")
	ErrIsDir       = errors.New("files: is a directory")
	ErrInvalidName = errors.New("files: invalid name")
	ErrInvalidPath = errors.New("files: path contains invalid characters")
	// ErrNotRegular: a named pipe, socket or device. Opening one like a
	// file can block forever (a pipe with no writer) or never end (a
	// device), so nothing here reads or writes them.
	ErrNotRegular = errors.New("files: not a regular file")
	ErrIntoSelf   = errors.New("files: destination is inside the source")
)

// maxNameBytes caps a single path segment (a file/directory name, not a
// full path) at the limit most real filesystems enforce for one
// component (ext4/most Linux filesystems: 255 bytes). Without this,
// validLeafName let an oversized name reach a real os.* call, which then
// fails with a raw ENAMETOOLONG the HTTP layer doesn't recognize as
// anything but an internal_error.
const maxNameBytes = 255

// Entry is one row in a directory listing or the result of a Stat.
type Entry struct {
	Name    string
	IsDir   bool
	IsLink  bool
	Size    int64
	ModTime time.Time
	Mode    string // e.g. "0755"
	Owner   string // "user:group", best-effort -- see owner_*.go
}

// cleanAbs returns p's OS-native cleaned, absolute form without touching
// the filesystem. Real disk operations here always use filepath (not a
// forced "/" convention like internal/samba/smbconf.go's share-path
// strings) because, unlike a path destined for smb.conf text, these paths
// are used directly as real OS calls -- filepath's OS-native handling is
// exactly what real I/O needs, and it happens to also make this package
// testable with real directories on any dev platform.
// cleanAbs returns an error rather than a bare bool so a NUL byte
// embedded in the path -- reachable via a JSON body's \u0000 escape --
// gets its own ErrInvalidPath instead of being folded into the generic
// "not allowed" case its callers used to return for every kind of
// malformed input. Go's filepath.Clean/IsAbs don't reject a NUL byte
// themselves (Go strings allow arbitrary bytes); without this check it
// previously sailed through the allowed-dirs check and only failed once
// it reached a real os.* syscall, as a raw *PathError{Err:
// syscall.EINVAL} the HTTP layer didn't recognize as anything but a 500.
//
// Also rejects any single path segment over maxNameBytes, the same cap
// validLeafName enforces for a newly-chosen name -- found by a security
// pass fuzzing GET /api/v1/files with a 5000-byte path segment, which
// reached a real os.Lstat and failed with a raw ENAMETOOLONG (not
// os.IsNotExist), falling through resolveDir's error handling as an
// unrecognized error and surfacing as a 500 instead of a clean 400.
// Listing/stat an *existing* arbitrary path never goes through
// validLeafName (that only runs for a name being freshly chosen, e.g.
// Mkdir/Rename), so this is the one place that covers every caller.
func cleanAbs(p string) (string, error) {
	p = DecodeName(p)
	if strings.IndexByte(p, 0) >= 0 {
		return "", ErrInvalidPath
	}
	if p == "" || !filepath.IsAbs(p) {
		return "", ErrNotAllowed
	}
	clean := filepath.Clean(p)
	if len(clean) >= maxPathBytes {
		return "", ErrInvalidPath
	}
	for _, seg := range strings.Split(clean, string(filepath.Separator)) {
		if len(seg) > maxNameBytes {
			return "", ErrInvalidPath
		}
	}
	return clean, nil
}

// maxPathBytes is Linux's PATH_MAX, which counts the final NUL.
const maxPathBytes = 4096

// allowed reports whether clean (already cleanAbs-ed) is one of
// allowedDirs or a descendant of one.
func allowed(clean string, allowedDirs []string) bool {
	for _, root := range allowedDirs {
		if inside(clean, filepath.Clean(root)) {
			return true
		}
	}
	return false
}

// isAllowedRoot reports whether clean (already cleanAbs-ed) is exactly one
// of allowedDirs, as opposed to merely a descendant of one.
func isAllowedRoot(clean string, allowedDirs []string) bool {
	for _, root := range allowedDirs {
		if clean == filepath.Clean(root) {
			return true
		}
	}
	return false
}

// resolveDir validates that dir is a real, existing, non-symlink directory
// inside one of allowedDirs, including every ancestor in its chain. Paths
// are resolved before they are authorized; a symlink into or through an
// allowed root is never followed. Returns the cleaned path.
func resolveDir(dir string, allowedDirs []string) (string, error) {
	clean, err := cleanAbs(dir)
	if err != nil {
		return "", err
	}
	if !allowed(clean, allowedDirs) {
		return "", ErrNotAllowed
	}
	info, err := os.Lstat(clean)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			return "", ErrNotFound
		}
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", ErrIsSymlink
	}
	// The allowed-dirs check above is purely lexical, so an
	// intermediate ancestor that is itself a symlink (e.g. a symlink placed
	// directly inside an allowed dir, pointing outside it) can still smuggle
	// a path here whose *real* location is outside every allowed dir. Check
	// that before inspecting clean's type: doing it after would let a
	// request through such an ancestor for a non-directory target return
	// ErrNotDir (a directory-vs-file oracle for arbitrary host paths)
	// instead of the same ErrNotAllowed a directory target gets.
	real, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", err
	}
	real = filepath.Clean(real)
	if !allowed(real, allowedDirs) {
		// clean already passed the lexical allowed() check above, so the
		// only way its resolved form can fail the same check is a symlink
		// somewhere in the ancestor chain leading outside every allowed
		// dir -- report it as such (ErrIsSymlink) rather than the generic
		// ErrNotAllowed, matching the leaf-is-a-symlink case above for a
		// consistent error code regardless of which position in the path
		// the symlink sits at.
		return "", ErrIsSymlink
	}
	if !info.IsDir() {
		return "", ErrNotDir
	}
	return clean, nil
}

// resolveEntry validates that path exists inside allowedDirs, including an
// ancestor-symlink check on its parent directory, and returns its cleaned
// form plus os.Lstat info (never following the leaf itself). Callers that
// would read through the entry (list into it, open its contents, copy it)
// must separately reject info.Mode()&os.ModeSymlink != 0; callers that only
// touch the entry's own directory slot (delete, rename) may proceed either
// way.
func resolveEntry(path string, allowedDirs []string) (string, os.FileInfo, error) {
	clean, err := cleanAbs(path)
	if err != nil {
		return "", nil, err
	}
	if !allowed(clean, allowedDirs) {
		return "", nil, ErrNotAllowed
	}
	parent := filepath.Dir(clean)
	if parent != clean {
		if _, err := resolveDir(parent, allowedDirs); err != nil {
			return "", nil, err
		}
	}
	info, err := os.Lstat(clean)
	if err != nil {
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
			return "", nil, ErrNotFound
		}
		return "", nil, err
	}
	return clean, info, nil
}

// validLeafName rejects anything that isn't a single, real path segment --
// no separators, no "." or "..", not empty, and no longer than a real
// filesystem's own per-component limit. Without the length check, a name
// over that limit used to reach a real os.Lstat/os.OpenFile call and fail
// with a raw ENAMETOOLONG the HTTP layer didn't recognize as anything but
// an internal_error -- every caller (Mkdir, Touch, Rename, Copy's
// override name, and upload's per-segment path parts) shares this one
// check, so fixing it here fixes all of them at once.
func validLeafName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > maxNameBytes {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00")
}

// beneath opens the allowed root that contains clean and returns clean's
// path relative to it. Every disk operation goes through the returned
// os.Root: it resolves names step by step from an open directory handle
// and refuses to leave it, so swapping a path for a symlink after the
// checks above cannot redirect Sambly (which runs as root) to a file
// outside the allowed directories.
func beneath(clean string, allowedDirs []string) (*os.Root, string, error) {
	best := ""
	for _, dir := range allowedDirs {
		d := filepath.Clean(dir)
		if inside(clean, d) && len(d) > len(best) {
			best = d
		}
	}
	if best == "" {
		return nil, "", ErrNotAllowed
	}
	rel, err := filepath.Rel(best, clean)
	if err != nil {
		return nil, "", ErrNotAllowed
	}
	root, err := os.OpenRoot(best)
	if err != nil {
		return nil, "", err
	}
	return root, rel, nil
}

// openChecked opens rel and proves the opened object is the very one
// Lstat just described: not a symlink, and not swapped in between.
// Non-blocking, so opening a pipe that appeared meanwhile cannot hang.
func openChecked(root *os.Root, rel string, flag int) (*os.File, os.FileInfo, error) {
	want, err := root.Lstat(rel)
	if err != nil {
		return nil, nil, err
	}
	if want.Mode()&os.ModeSymlink != 0 {
		return nil, nil, ErrIsSymlink
	}
	if !want.IsDir() && !want.Mode().IsRegular() {
		return nil, nil, ErrNotRegular
	}
	f, err := root.OpenFile(rel, flag|openNonblock, 0)
	if err != nil {
		return nil, nil, err
	}
	got, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !os.SameFile(want, got) {
		f.Close()
		return nil, nil, ErrIsSymlink
	}
	return f, got, nil
}

// openRegular is openChecked for something whose bytes will be read or
// written.
func openRegular(root *os.Root, rel string, flag int) (*os.File, os.FileInfo, error) {
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, nil, err
	}
	if info.IsDir() {
		return nil, nil, ErrIsDir
	}
	return openChecked(root, rel, flag)
}

func toEntry(name string, info os.FileInfo) Entry {
	isLink := info.Mode()&os.ModeSymlink != 0
	return Entry{
		Name:    name,
		IsDir:   info.IsDir(),
		IsLink:  isLink,
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Mode:    modeString(info),
		Owner:   ownerName(info),
	}
}

func modeString(info os.FileInfo) string {
	return "0" + strconv.FormatUint(uint64(info.Mode().Perm()), 8)
}

func readDir(root *os.Root, rel string) ([]os.DirEntry, error) {
	f, _, err := openChecked(root, rel, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

// List returns dir's contents, sorted directories-first then by name.
func List(dir string, allowedDirs []string) ([]Entry, error) {
	clean, err := resolveDir(dir, allowedDirs)
	if err != nil {
		return nil, err
	}
	root, rel, err := beneath(clean, allowedDirs)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dirEntries, err := readDir(root, rel)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(dirEntries))
	for _, de := range dirEntries {
		if tempName.MatchString(de.Name()) {
			dropStaleTemp(root, rel, de)
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue // vanished between readdir and stat -- skip, not fatal
		}
		out = append(out, toEntry(de.Name(), info))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// Stat returns a single entry's info (the "Properties" panel). Also the
// only supported way to ask about an allowed root directory itself (e.g.
// the share wizard's path-exists check, run against a bare "/home") --
// resolveEntry's ancestor check would otherwise 403 it, since a root's
// own parent is by definition outside every allowed dir. That check
// exists to stop a *mutation* (Delete/Rename/Move all keep it, and
// deliberately still refuse to touch an allowed root itself), so it's
// bypassed here only for this read-only case.
func Stat(path string, allowedDirs []string) (Entry, error) {
	if clean, err := cleanAbs(path); err == nil && isAllowedRoot(clean, allowedDirs) {
		info, err := os.Lstat(clean)
		if err != nil {
			if os.IsNotExist(err) {
				return Entry{}, ErrNotFound
			}
			return Entry{}, err
		}
		return toEntry(filepath.Base(clean), info), nil
	}
	clean, info, err := resolveEntry(path, allowedDirs)
	if err != nil {
		return Entry{}, err
	}
	return toEntry(filepath.Base(clean), info), nil
}

// newChild validates that name can be created inside dir and returns the
// root and relative path to create it with. The caller closes the root.
//
// dir's own authorization/existence check runs before name's mere
// well-formedness, so probing a disallowed/nonexistent dir with a
// deliberately malformed name can't mask what resolveDir would have said
// about dir itself.
func newChild(dir, name string, allowedDirs []string) (*os.Root, string, error) {
	clean, err := resolveDir(dir, allowedDirs)
	if err != nil {
		return nil, "", err
	}
	name = DecodeName(name)
	if !validLeafName(name) {
		return nil, "", ErrInvalidName
	}
	root, rel, err := beneath(clean, allowedDirs)
	if err != nil {
		return nil, "", err
	}
	rel = filepath.Join(rel, name)
	if _, err := root.Lstat(rel); err == nil {
		root.Close()
		return nil, "", ErrExists
	} else if !os.IsNotExist(err) {
		root.Close()
		return nil, "", err
	}
	return root, rel, nil
}

// shareIn lets the group of the directory rel was just put in use it, and
// everything below it, as it may use that directory. A share's folder is
// setgid and belongs to the share's own group (samba.PrepareShareRoot); what
// Sambly, running as root, creates or moves in there would otherwise be
// closed to the share's members. Outside such a directory it does nothing.
func shareIn(root *os.Root, rel string) error {
	parent, err := root.Lstat(filepath.Dir(rel))
	if err != nil {
		return err
	}
	if parent.Mode()&os.ModeSetgid == 0 {
		return nil
	}
	gid, ok := groupOf(parent)
	if !ok {
		return nil
	}
	return shareTree(root, rel, gid, parent.Mode().Perm()&0070)
}

func shareTree(root *os.Root, rel string, gid int, bits os.FileMode) error {
	// On the opened object, like applyPerm: a name swapped for a link in the
	// meantime changes nothing elsewhere.
	f, info, err := openChecked(root, rel, os.O_RDONLY)
	if err == ErrIsSymlink || err == ErrNotRegular {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if g, ok := groupOf(info); ok && g != gid {
		if err := chownFile(f, -1, gid); err != nil {
			return err
		}
	}
	mode := info.Mode().Perm() | bits&0060
	if info.IsDir() {
		mode |= bits&0010 | os.ModeSetgid
	} else if info.Mode()&0100 != 0 {
		mode |= bits & 0010 // a program stays one
	}
	if err := f.Chmod(mode | info.Mode()&os.ModeSticky); err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	entries, err := f.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := shareTree(root, filepath.Join(rel, e.Name()), gid, bits); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// Mkdir creates a new, empty directory named name inside dir.
func Mkdir(dir, name string, allowedDirs []string) error {
	root, rel, err := newChild(dir, name, allowedDirs)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir(rel, 0755); err != nil {
		return existsErr(err)
	}
	return shareIn(root, rel)
}

// Touch creates a new, empty file named name inside dir -- Mkdir's
// counterpart for the file browser's "New file" action. Never truncates
// an existing path (O_EXCL), matching Mkdir's own ErrExists behavior.
func Touch(dir, name string, allowedDirs []string) error {
	root, rel, err := newChild(dir, name, allowedDirs)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return existsErr(err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	return shareIn(root, rel)
}

func existsErr(err error) error {
	if os.IsExist(err) {
		return ErrExists
	}
	return err
}

// Delete removes path -- recursively if it's a real directory, otherwise
// (a file, or a symlink even if it points at a directory) as a single
// entry. Never follows a symlink to delete its target.
func Delete(path string, allowedDirs []string) error {
	clean, info, err := resolveEntry(path, allowedDirs)
	if err != nil {
		return err
	}
	if isAllowedRoot(clean, allowedDirs) {
		return ErrNotAllowed // one root can lie inside another
	}
	root, rel, err := beneath(clean, allowedDirs)
	if err != nil {
		return err
	}
	defer root.Close()
	if info.IsDir() {
		return root.RemoveAll(rel)
	}
	return root.Remove(rel)
}

// Rename changes path's own leaf name in place (the design's inline,
// F2-triggered rename -- it never moves an item to a different directory;
// see Move for that).
func Rename(path, newName string, allowedDirs []string) error {
	clean, _, err := resolveEntry(path, allowedDirs)
	if err != nil {
		return err
	}
	if isAllowedRoot(clean, allowedDirs) {
		return ErrNotAllowed // one root can lie inside another
	}
	root, rel, err := newChild(filepath.Dir(clean), newName, allowedDirs)
	if err != nil {
		return err
	}
	defer root.Close()
	return moveEntry(root, filepath.Join(filepath.Dir(rel), filepath.Base(clean)), root, rel)
}

// moveEntry renames without ever replacing something that appeared at the
// destination after the caller's own check.
func moveEntry(srcRoot *os.Root, src string, dstRoot *os.Root, dst string) error {
	srcDir, _, err := openChecked(srcRoot, filepath.Dir(src), os.O_RDONLY)
	if err != nil {
		return err
	}
	defer srcDir.Close()
	dstDir, _, err := openChecked(dstRoot, filepath.Dir(dst), os.O_RDONLY)
	if err != nil {
		return err
	}
	defer dstDir.Close()
	return existsErr(renameNoReplace(srcDir, filepath.Base(src), dstDir, filepath.Base(dst)))
}

// inside reports whether p is dir itself or somewhere below it.
func inside(p, dir string) bool {
	const sep = string(filepath.Separator)
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, sep)+sep) // dir may be "/"
}

// Move relocates src to be a child of dstDir, keeping its own base name.
// Falls back to a recursive copy + delete when the two paths are on
// different filesystems (os.Rename's ErrCrossDevice) -- realistic here
// since /home and /mnt are commonly separate mounts. That copy keeps
// owner, full mode and timestamps, so a move looks the same either way.
func Move(src, dstDir string, allowedDirs []string) error {
	cleanSrc, info, err := resolveEntry(src, allowedDirs)
	if err != nil {
		return err
	}
	if isAllowedRoot(cleanSrc, allowedDirs) {
		return ErrNotAllowed // one root can lie inside another
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return ErrIsSymlink
	}
	dstRoot, dst, err := newChild(dstDir, filepath.Base(cleanSrc), allowedDirs)
	if err != nil {
		return err
	}
	defer dstRoot.Close()
	if cleanDst, err := cleanAbs(dstDir); err == nil && info.IsDir() && inside(cleanDst, cleanSrc) {
		return ErrIntoSelf
	}
	srcRoot, srcRel, err := beneath(cleanSrc, allowedDirs)
	if err != nil {
		return err
	}
	defer srcRoot.Close()
	err = moveEntry(srcRoot, srcRel, dstRoot, dst)
	if err == nil {
		return shareIn(dstRoot, dst)
	}
	if err == ErrNotRegular || !isCrossDevice(err) {
		return err
	}
	if err := copyTree(srcRoot, srcRel, dstRoot, dst, true); err != nil {
		if err != ErrExists {
			dstRoot.RemoveAll(dst)
		}
		return err
	}
	if err := shareIn(dstRoot, dst); err != nil {
		return err
	}
	return srcRoot.RemoveAll(srcRel)
}

// Copy duplicates src as a new child of dstDir, under name if given (e.g.
// the file browser's own "name (copy)" fallback when pasting into the
// source's own directory) or src's own base name otherwise. Refuses to
// read through a symlink.
func Copy(src, dstDir, name string, allowedDirs []string) error {
	cleanSrc, info, err := resolveEntry(src, allowedDirs)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return ErrIsSymlink
	}
	if name == "" {
		name = filepath.Base(cleanSrc)
	}
	dstRoot, dst, err := newChild(dstDir, name, allowedDirs)
	if err != nil {
		return err
	}
	defer dstRoot.Close()
	if cleanDst, err := cleanAbs(dstDir); err == nil && info.IsDir() && inside(cleanDst, cleanSrc) {
		return ErrIntoSelf
	}
	srcRoot, srcRel, err := beneath(cleanSrc, allowedDirs)
	if err != nil {
		return err
	}
	defer srcRoot.Close()
	if err := copyTree(srcRoot, srcRel, dstRoot, dst, false); err != nil {
		if err != ErrExists {
			dstRoot.RemoveAll(dst)
		}
		return err
	}
	return shareIn(dstRoot, dst)
}

// copyTree copies src to dst, which must not exist yet (ErrExists, with
// nothing created, if it does). keepMeta also carries owner, special mode
// bits and timestamps over.
func copyTree(srcRoot *os.Root, src string, dstRoot *os.Root, dst string, keepMeta bool) error {
	in, info, err := openChecked(srcRoot, src, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer in.Close()
	if isKernelFS(in) {
		return ErrNotRegular
	}
	if info.IsDir() {
		if err := dstRoot.Mkdir(dst, info.Mode().Perm()|0700); err != nil {
			return existsErr(err)
		}
		entries, err := in.ReadDir(-1)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := copyTree(srcRoot, filepath.Join(src, e.Name()), dstRoot, filepath.Join(dst, e.Name()), keepMeta); err != nil {
				if err == ErrExists {
					return ErrNotFound // changed underneath us; never a clash of ours
				}
				return err
			}
		}
		out, _, err := openChecked(dstRoot, dst, os.O_RDONLY)
		if err != nil {
			return err
		}
		defer out.Close()
		if keepMeta {
			return copyMeta(out, info, in)
		}
		return out.Chmod(info.Mode().Perm() | setgidOf(out))
	}
	out, err := dstRoot.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return existsErr(err)
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if keepMeta {
		if err := copyMeta(out, info, in); err != nil {
			return err
		}
	}
	return out.Close()
}

// setgidOf returns the setgid bit f already has: a directory created
// inside a share inherits it, and a plain Chmod would drop it.
func setgidOf(f *os.File) os.FileMode {
	if info, err := f.Stat(); err == nil {
		return info.Mode() & os.ModeSetgid
	}
	return 0
}

// copyMeta gives out the owner, complete mode, extended attributes and
// modification time of in.
func copyMeta(out *os.File, info os.FileInfo, in *os.File) error {
	copyOwner(out, info)
	copyXattrs(out, in)
	// After the owner: chown clears setuid/setgid.
	if err := out.Chmod(info.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)); err != nil {
		return err
	}
	return setMtime(out, info.ModTime())
}

// tempName matches what writeAtomic and Extract call their unfinished work.
var tempName = regexp.MustCompile(`^\.sambly-[0-9a-f]{16}\.tmp$`)

// dropStaleTemp removes unfinished work that a crash or power cut left in
// dir; nothing being written goes a day without a change.
func dropStaleTemp(root *os.Root, dir string, e os.DirEntry) {
	if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
		if err := root.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			slog.Warn("removing an old temporary file", "name", e.Name(), "error", err)
		}
	}
}

// writeAtomic puts r's content at rel in one step: it is written to a
// temporary file next to it first and only then renamed into place. A
// full disk, a broken upload or a crash leaves the old file as it was, and
// nobody ever reads half a file.
//
// An existing file is only replaced when replace is set, and keeps its
// owner, mode and extended attributes (POSIX ACLs, Samba's DOS
// attributes).
func writeAtomic(root *os.Root, rel string, r io.Reader, replace bool) error {
	var old *os.File
	if replace {
		f, _, err := openRegular(root, rel, os.O_RDONLY)
		if err != nil {
			return err
		}
		old = f
		defer old.Close()
	}

	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(rel), ".sambly-"+hex.EncodeToString(suffix)+".tmp")
	perm := os.FileMode(0644)
	if replace {
		perm = 0600 // never briefly more readable than the file it replaces
	}
	out, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		out.Close()
		if !done {
			root.Remove(tmp)
		}
	}()
	if _, err := io.Copy(out, r); err != nil {
		return err
	}
	if replace {
		info, err := old.Stat()
		if err != nil {
			return err
		}
		copyOwner(out, info)
		copyXattrs(out, old)
		// Like any write, new content drops setuid, setgid and capabilities.
		if err := out.Chmod(info.Mode() & (os.ModePerm | os.ModeSticky)); err != nil {
			return err
		}
	}
	if !replace {
		if err := shareIn(root, tmp); err != nil {
			return err
		}
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if replace {
		err = root.Rename(tmp, rel)
	} else {
		err = moveEntry(root, tmp, root, rel)
	}
	done = err == nil
	return err
}

// ResolveUploadDir validates baseDir and, if relSubpath names a folder
// upload's relative directory, safely creates it one segment at a time --
// refusing to step through a pre-existing symlink at any level, and
// refusing ".."/absolute segments -- returning the final, real directory
// to write the uploaded file into.
func ResolveUploadDir(baseDir, relSubpath string, allowedDirs []string) (string, error) {
	clean, err := resolveDir(baseDir, allowedDirs)
	if err != nil {
		return "", err
	}
	relSubpath = strings.Trim(filepath.ToSlash(DecodeName(relSubpath)), "/")
	if relSubpath == "" {
		return clean, nil
	}
	root, rel, err := beneath(clean, allowedDirs)
	if err != nil {
		return "", err
	}
	defer root.Close()
	cur := clean
	for _, part := range strings.Split(relSubpath, "/") {
		if !validLeafName(part) {
			return "", ErrInvalidName
		}
		cur, rel = filepath.Join(cur, part), filepath.Join(rel, part)
		info, err := root.Lstat(rel)
		switch {
		case err == nil:
			if info.Mode()&os.ModeSymlink != 0 {
				return "", ErrIsSymlink
			}
			if !info.IsDir() {
				return "", ErrNotDir
			}
		case os.IsNotExist(err):
			// Another upload of the same folder may create it first.
			mkErr := root.Mkdir(rel, 0755)
			if mkErr == nil {
				mkErr = shareIn(root, rel)
			}
			if mkErr != nil && !os.IsExist(mkErr) {
				return "", mkErr
			}
		default:
			return "", err
		}
	}
	return cur, nil
}

// WriteUpload streams r into a file named name inside dir (already resolved
// by ResolveUploadDir). Refuses to overwrite an existing entry unless
// overwrite is set (the browser's own overwrite-confirmation flow), and
// refuses to overwrite through a directory or a symlink even then.
func WriteUpload(dir, name string, r io.Reader, overwrite bool, allowedDirs []string) error {
	name = DecodeName(name)
	if !validLeafName(name) {
		return ErrInvalidName
	}
	root, rel, err := beneath(filepath.Clean(dir), allowedDirs)
	if err != nil {
		return err
	}
	defer root.Close()
	rel = filepath.Join(rel, name)
	_, err = root.Lstat(rel)
	switch {
	case os.IsNotExist(err):
		return writeAtomic(root, rel, r, false)
	case err != nil:
		return err
	case !overwrite:
		return ErrExists
	}
	return writeAtomic(root, rel, r, true)
}

// OpenForDownload opens path for reading, refusing a directory, a symlink
// (never read through one) or anything that isn't a regular file.
func OpenForDownload(path string, allowedDirs []string) (*os.File, os.FileInfo, error) {
	clean, _, err := resolveEntry(path, allowedDirs)
	if err != nil {
		return nil, nil, err
	}
	root, rel, err := beneath(clean, allowedDirs)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	return openRegular(root, rel, os.O_RDONLY)
}
