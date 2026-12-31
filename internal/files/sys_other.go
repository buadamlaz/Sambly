//go:build !linux

package files

import (
	"os"
	"path/filepath"
	"time"
)

// Development-machine stand-ins; Sambly only runs in production on Linux.

const openNonblock = 0

func renameNoReplace(srcDir *os.File, src string, dstDir *os.File, dst string) error {
	target := filepath.Join(dstDir.Name(), dst)
	if _, err := os.Lstat(target); err == nil {
		return os.ErrExist
	}
	return os.Rename(filepath.Join(srcDir.Name(), src), target)
}

func copyOwner(*os.File, os.FileInfo)    {}
func chownFile(*os.File, int, int) error { return nil }
func setMtime(*os.File, time.Time) error { return nil }
func groupOf(os.FileInfo) (int, bool)    { return 0, false }
func copyXattrs(_, _ *os.File)           {}
func freeBytes(*os.File) (uint64, bool)  { return 0, false }
func isKernelFS(*os.File) bool           { return false }
func IsDiskFull(error) bool              { return false }

var errNotDirSys error = os.ErrInvalid
