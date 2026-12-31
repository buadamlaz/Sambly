package samba

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
)

var (
	// ErrPathIsFile: smbd requires a share's path to be a directory, so
	// continuing would write a share smb.conf can never actually serve.
	ErrPathIsFile = errors.New("samba: share path exists and is a file, not a directory")
	// ErrPathSymlink: a symlink in the path can lead anywhere, whatever
	// the path itself looks like.
	ErrPathSymlink = errors.New("samba: share path goes through a symbolic link")
	ErrPathOutside = errors.New("samba: share path is outside the allowed directories")
)

// ShareRoot is what PrepareShareRoot did.
type ShareRoot struct {
	// Created: the directory did not exist before.
	Created bool
	// Untouched: the path is one of the allowed directories themselves
	// (/home, /mnt/storage, ...) or a system directory (SystemDir). Others
	// depend on its owner and mode, so both were left alone.
	Untouched bool
}

// SystemDir reports whether p belongs to the operating system: "/", its
// standard directories, and everything in those that hold programs,
// settings or service data. Giving one of them to a share's group would
// break the machine (/etc), lock everyone out (/home) or stop a service
// (/var/lib/postgresql), so PrepareShareRoot leaves them as they are.
func SystemDir(p string) bool {
	p = cleanUnixPath(p)
	switch p {
	case "/", "/home", "/media", "/mnt", "/opt", "/srv", "/tmp", "/var":
		return true
	}
	if path.Dir(p) == "/var" {
		return true
	}
	for _, d := range []string{"/bin", "/boot", "/dev", "/etc", "/lib", "/lib32", "/lib64", "/libx32", "/proc", "/root", "/run",
		"/sbin", "/sys", "/usr", "/var/cache", "/var/lib", "/var/log", "/var/spool"} {
		if p != "" && beneathDir(p, d) {
			return true
		}
	}
	return false
}

// PrepareShareRoot makes sure a share's directory exists, belongs to group
// gid (its owning user stays) and has mode plus the setgid bit, so that
// new files created under it -- by anything, not just Samba -- inherit the
// right group. Never recursive: existing contents are not touched.
//
// The path must be lexically allowed already (PathAllowed). Here it is
// walked on disk, inside the allowed directory and without following
// links, and only the directory that was actually opened is changed.
func PrepareShareRoot(sharePath, mode string, gid int, allowedDirs []string) (ShareRoot, error) {
	var res ShareRoot
	bits, err := strconv.ParseUint(mode, 8, 32)
	if err != nil {
		return res, fmt.Errorf("samba: invalid mode %q: %w", mode, err)
	}
	clean := cleanUnixPath(sharePath)
	base := ""
	for _, d := range allowedDirs {
		if dc := cleanUnixPath(d); dc != "" && beneathDir(clean, dc) && len(dc) > len(base) {
			base = dc
		}
	}
	if base == "" {
		return res, ErrPathOutside
	}
	if clean == base {
		info, err := os.Stat(clean)
		if err != nil {
			return res, fmt.Errorf("samba: checking share path: %w", err)
		}
		if !info.IsDir() {
			return res, ErrPathIsFile
		}
		res.Untouched = true
		return res, nil
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return res, fmt.Errorf("samba: opening %s: %w", base, err)
	}
	defer root.Close()

	rel := ""
	for _, part := range strings.Split(strings.TrimPrefix(strings.TrimPrefix(clean, base), "/"), "/") {
		rel = path.Join(rel, part)
		info, err := root.Lstat(rel)
		switch {
		case os.IsNotExist(err):
			if err := root.Mkdir(rel, 0o755); err != nil {
				return res, fmt.Errorf("samba: creating share path: %w", err)
			}
			res.Created = true
		case err != nil:
			return res, fmt.Errorf("samba: checking share path: %w", err)
		case info.Mode()&os.ModeSymlink != 0:
			return res, ErrPathSymlink
		case !info.IsDir():
			return res, ErrPathIsFile
		}
	}

	if !res.Created && SystemDir(clean) {
		res.Untouched = true
		return res, nil
	}

	want, err := root.Lstat(rel)
	if err != nil {
		return res, fmt.Errorf("samba: checking share path: %w", err)
	}
	dir, err := root.Open(rel)
	if err != nil {
		return res, fmt.Errorf("samba: opening share path: %w", err)
	}
	defer dir.Close()
	got, err := dir.Stat()
	if err != nil {
		return res, fmt.Errorf("samba: checking share path: %w", err)
	}
	if !os.SameFile(want, got) {
		return res, ErrPathSymlink
	}
	uid, err := fileUID(got)
	if err != nil {
		return res, fmt.Errorf("samba: reading share path owner: %w", err)
	}
	if err := dir.Chown(uid, gid); err != nil {
		return res, fmt.Errorf("samba: chown share path: %w", err)
	}
	// After the chown, which may clear setgid.
	perm := os.FileMode(bits & 0o777)
	if bits&0o1000 != 0 {
		perm |= os.ModeSticky
	}
	if err := dir.Chmod(perm | os.ModeSetgid); err != nil {
		return res, fmt.Errorf("samba: chmod share path: %w", err)
	}
	return res, nil
}

// RemoveEmptyShareRoot undoes a directory PrepareShareRoot created for a
// share that then failed. Anything not empty stays.
func RemoveEmptyShareRoot(sharePath string) { _ = os.Remove(cleanUnixPath(sharePath)) }
