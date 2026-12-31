//go:build !linux

package files

// isCrossDevice's real check is Linux-specific (syscall.EXDEV); Sambly
// only ever runs in production on Linux, so a non-Linux dev build simply
// never takes the copy+delete fallback path -- same-filesystem renames in
// local testing are unaffected.
func isCrossDevice(err error) bool {
	return false
}
