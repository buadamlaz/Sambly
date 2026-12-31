//go:build linux

package files

import (
	"errors"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const openNonblock = syscall.O_NONBLOCK

// renameNoReplace moves srcDir/src to dstDir/dst relative to the two open
// directories, failing with EEXIST rather than replacing anything.
func renameNoReplace(srcDir *os.File, src string, dstDir *os.File, dst string) error {
	err := unix.Renameat2(int(srcDir.Fd()), src, int(dstDir.Fd()), dst, unix.RENAME_NOREPLACE)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		// Some filesystems (FUSE, CIFS) lack the no-replace flag: check,
		// then rename. EINVAL can also be genuine; the plain call then
		// reports it again.
		var st unix.Stat_t
		if statErr := unix.Fstatat(int(dstDir.Fd()), dst, &st, unix.AT_SYMLINK_NOFOLLOW); statErr == nil {
			return unix.EEXIST
		}
		err = unix.Renameat(int(srcDir.Fd()), src, int(dstDir.Fd()), dst)
	}
	return err
}

// copyOwner is best-effort: without the privilege (tests, a non-root run)
// the file simply stays with whoever created it.
func copyOwner(f *os.File, info os.FileInfo) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		_ = f.Chown(int(st.Uid), int(st.Gid))
	}
}

func chownFile(f *os.File, uid, gid int) error { return f.Chown(uid, gid) }

func setMtime(f *os.File, t time.Time) error {
	tv := []unix.Timeval{unix.NsecToTimeval(t.UnixNano()), unix.NsecToTimeval(t.UnixNano())}
	return unix.Futimes(int(f.Fd()), tv)
}

// copyXattrs is best-effort too: a filesystem without them is no reason to
// refuse a save.
func copyXattrs(dst, src *os.File) {
	size, err := unix.Flistxattr(int(src.Fd()), nil)
	if err != nil || size <= 0 {
		return
	}
	buf := make([]byte, size)
	if size, err = unix.Flistxattr(int(src.Fd()), buf); err != nil {
		return
	}
	start := 0
	for i := 0; i < size; i++ {
		if buf[i] != 0 {
			continue
		}
		name := string(buf[start:i])
		start = i + 1
		if name == "security.capability" {
			continue
		}
		n, err := unix.Fgetxattr(int(src.Fd()), name, nil)
		if err != nil || n < 0 {
			continue
		}
		val := make([]byte, n)
		if n > 0 {
			if n, err = unix.Fgetxattr(int(src.Fd()), name, val); err != nil {
				continue
			}
		}
		_ = unix.Fsetxattr(int(dst.Fd()), name, val[:n], 0)
	}
}

// freeBytes is how much an ordinary user could still write where f lives.
func freeBytes(f *os.File) (uint64, bool) {
	var st unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &st); err != nil {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}

// isKernelFS reports whether f lies in /proc or /sys. Its files are made up
// by the kernel as they are read (/proc/kcore claims 128 TB), so they can
// be looked at but not copied or packed.
func isKernelFS(f *os.File) bool {
	var st unix.Statfs_t
	return unix.Fstatfs(int(f.Fd()), &st) == nil && (st.Type == unix.PROC_SUPER_MAGIC || st.Type == unix.SYSFS_MAGIC)
}

// IsDiskFull reports whether err means the disk (or a quota) is full.
func IsDiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

var errNotDirSys error = syscall.ENOTDIR

func groupOf(info os.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Gid), true
}
