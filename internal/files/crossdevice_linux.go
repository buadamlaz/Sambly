//go:build linux

package files

import (
	"errors"
	"syscall"
)

// isCrossDevice reports whether err is os.Rename's "invalid cross-device
// link" failure -- expected whenever the two paths land on different
// mounts, realistic here since /home and /mnt are commonly separate.
func isCrossDevice(err error) bool {
	return errors.Is(err, syscall.EXDEV)
}
