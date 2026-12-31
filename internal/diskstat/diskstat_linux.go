//go:build linux

package diskstat

import "syscall"

// Stat reads the free/total space of the filesystem containing path via
// statfs(2) -- the only platform Sambly actually ships on.
func Stat(path string) (Usage, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return Usage{}, err
	}
	bsize := uint64(st.Bsize)
	return Usage{
		TotalBytes: st.Blocks * bsize,
		FreeBytes:  st.Bavail * bsize,
	}, nil
}
