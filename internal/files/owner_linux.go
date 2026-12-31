//go:build linux

package files

import (
	"os"
	"os/user"
	"strconv"
	"syscall"
)

// ownerName resolves a file's Unix owner and group to "user:group",
// best-effort -- an unresolvable half is simply omitted (never the
// platform's problem to solve on a non-Linux dev build; see
// owner_other.go), and "" if neither uid nor gid resolves to a name.
func ownerName(info os.FileInfo) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	name := ""
	if u, err := user.LookupId(strconv.FormatUint(uint64(stat.Uid), 10)); err == nil {
		name = u.Username
	}
	group := ""
	if g, err := user.LookupGroupId(strconv.FormatUint(uint64(stat.Gid), 10)); err == nil {
		group = g.Name
	}
	switch {
	case name != "" && group != "":
		return name + ":" + group
	case name != "":
		return name
	case group != "":
		return ":" + group
	default:
		return ""
	}
}
