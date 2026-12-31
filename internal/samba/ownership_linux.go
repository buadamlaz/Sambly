//go:build linux

package samba

import (
	"fmt"
	"os"
	"syscall"
)

// keepOwner gives path the owner and group info has, as far as allowed.
func keepOwner(path string, info os.FileInfo) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		_ = os.Chown(path, int(st.Uid), int(st.Gid))
	}
}

// fileUID reads info's owning UID -- used by PrepareShareRoot to
// chown a share's root to a new group while leaving its existing owner
// untouched.
func fileUID(info os.FileInfo) (int, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("samba: could not read owner of %s", info.Name())
	}
	return int(st.Uid), nil
}

const openNonblock = syscall.O_NONBLOCK

func fileGID(info os.FileInfo) (int, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("samba: could not read group of %s", info.Name())
	}
	return int(st.Gid), nil
}
