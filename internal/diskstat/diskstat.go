// Package diskstat reports free/used space for the filesystem a given
// path lives on -- used by the Shares screen's usage bar. This is real
// filesystem-level disk usage (statfs), not a per-share quota: Sambly
// has no quota system, so it never claims to show one.
package diskstat

// Usage is one filesystem's total/free space, in bytes, as of the
// moment Stat was called.
type Usage struct {
	TotalBytes uint64
	FreeBytes  uint64
}

// UsedPercent is 0 when TotalBytes is 0 (e.g. Stat failed and the
// caller passed through a zero value) rather than dividing by zero.
func (u Usage) UsedPercent() int {
	if u.TotalBytes == 0 {
		return 0
	}
	used := u.TotalBytes - u.FreeBytes
	return int(used * 100 / u.TotalBytes)
}
