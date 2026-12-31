//go:build !linux

package files

import "os"

// ownerName has no portable equivalent outside Linux -- Sambly only ever
// runs in production on Linux (see internal/diskstat for the same split);
// this stub exists solely so the package still builds on a Windows dev
// machine.
func ownerName(info os.FileInfo) string {
	return ""
}
