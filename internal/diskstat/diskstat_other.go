//go:build !linux

package diskstat

import "fmt"

// Stat has no implementation outside Linux -- Sambly only ever deploys
// there. This exists purely so the package still compiles on a
// developer's own machine (e.g. Windows) while working on unrelated
// code; callers must already treat a Stat error as "usage unknown,"
// never as a hard failure.
func Stat(path string) (Usage, error) {
	return Usage{}, fmt.Errorf("diskstat: not supported on this platform")
}
