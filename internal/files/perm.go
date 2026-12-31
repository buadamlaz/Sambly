package files

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

var (
	ErrInvalidMode   = errors.New("files: invalid permission mode")
	ErrInvalidOwner  = errors.New("files: invalid owner")
	ErrWorldWritable = errors.New("files: mode would make the item world-writable")
)

// SetPermissions applies mode -- and, when owner is non-empty, an owner
// and/or group change -- to path, and to every non-symlink descendant when
// path is a directory (the file browser's own "changes apply recursively
// to directories" note). owner is "user", ":group", or "user:group"; an
// empty half of it leaves that half unchanged. A symlink -- the entry
// itself, or any descendant encountered while descending -- is left
// untouched entirely: Linux has no real per-symlink mode, so chmod-ing
// one's path would silently reach through to whatever it points at (the
// same never-operate-through-a-symlink boundary as Copy/Move/
// OpenForDownload).
//
// A mode whose "other" class can write is refused outright. Sambly's own
// share ACL drawer is the only place that permits a world-writable mode,
// and only after an explicit warning the admin must acknowledge; this
// quicker per-file modal has no room for that same confirmation, so it
// declines rather than silently allowing something the flagship editor
// treats as dangerous.
func SetPermissions(path, mode, owner string, allowedDirs []string) error {
	// The target's own authorization/existence check runs before
	// validating mode/owner's mere well-formedness -- otherwise a caller
	// probing a disallowed/nonexistent path could always mask that with a
	// deliberately malformed mode or owner, learning nothing about the
	// real target while still confirming the request reached this far.
	clean, info, err := resolveEntry(path, allowedDirs)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return ErrIsSymlink
	}
	if filepath.Dir(clean) == clean {
		return ErrNotAllowed // recursive: "/" would be the whole system
	}

	perm, err := parseMode(mode)
	if err != nil {
		return err
	}
	if perm&0002 != 0 {
		return ErrWorldWritable
	}
	uid, gid, err := parseOwner(owner)
	if err != nil {
		return err
	}

	root, rel, err := beneath(clean, allowedDirs)
	if err != nil {
		return err
	}
	defer root.Close()
	return applyPerm(root, rel, perm, uid, gid)
}

func applyPerm(root *os.Root, rel string, perm os.FileMode, uid, gid int) error {
	// Everything happens on the opened object, never on its path again: a
	// name swapped for a symlink in the meantime changes nothing outside.
	f, info, err := openChecked(root, rel, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	if uid >= 0 || gid >= 0 {
		if err := chownFile(f, uid, gid); err != nil {
			return err
		}
	}
	if !info.IsDir() {
		return f.Chmod(perm)
	}
	filePerm := perm
	// setgid on a directory is what keeps a share's new files in the
	// share's group; the mode field can't show it, so it is left alone.
	// Whoever may read a directory needs "x" to use it. One mode serves files
	// and directories here, so 640 must not lock everyone out of the latter.
	perm |= perm & 0444 >> 2
	if err := f.Chmod(perm | info.Mode()&os.ModeSetgid); err != nil {
		return err
	}
	perm = filePerm
	entries, err := f.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, e := range entries {
		// Symlinks, pipes, sockets and devices are left untouched.
		if !e.IsDir() && !e.Type().IsRegular() {
			continue
		}
		err := applyPerm(root, filepath.Join(rel, e.Name()), perm, uid, gid)
		if err != nil && !os.IsNotExist(err) && err != ErrIsSymlink && err != ErrNotRegular {
			return err
		}
	}
	return nil
}

// parseMode accepts the file browser's own octal-mode field: 1-4 digits,
// each 0-7, matching the design's own input mask (which strips anything
// else as the admin types). A 4th digit other than 0 (setuid/setgid/
// sticky) is refused, so this endpoint can never be used to plant a setuid
// bit -- and never claims to have set one.
func parseMode(mode string) (os.FileMode, error) {
	if len(mode) < 1 || len(mode) > 4 {
		return 0, ErrInvalidMode
	}
	for _, c := range mode {
		if c < '0' || c > '7' {
			return 0, ErrInvalidMode
		}
	}
	v, err := strconv.ParseUint(mode, 8, 32)
	if err != nil || v > 0777 {
		return 0, ErrInvalidMode
	}
	return os.FileMode(v), nil
}

// parseOwner splits "user:group" -- either half optional -- into uid/gid,
// -1 meaning "leave unchanged" (os.Chown's own convention, threaded
// straight through by applyPerm). An empty owner string leaves both
// unchanged.
func parseOwner(owner string) (uid, gid int, err error) {
	uid, gid = -1, -1
	if owner == "" {
		return uid, gid, nil
	}
	name, group, _ := strings.Cut(owner, ":")
	if name != "" {
		u, lookErr := user.Lookup(name)
		if lookErr != nil {
			return 0, 0, ErrInvalidOwner
		}
		uid, err = strconv.Atoi(u.Uid)
		if err != nil {
			return 0, 0, ErrInvalidOwner
		}
	}
	if group != "" {
		g, lookErr := user.LookupGroup(group)
		if lookErr != nil {
			return 0, 0, ErrInvalidOwner
		}
		gid, err = strconv.Atoi(g.Gid)
		if err != nil {
			return 0, 0, ErrInvalidOwner
		}
	}
	return uid, gid, nil
}
