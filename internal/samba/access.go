package samba

import (
	"context"
	"os/user"
	"slices"
	"strconv"
	"strings"
)

// AccessLevel is how far a user gets into a share.
type AccessLevel int

const (
	NoAccess AccessLevel = iota
	ReadAccess
	WriteAccess
)

// Access works out what sh allows username, following smbd's own order:
// valid users, then write list over read list over "read only".
func Access(ctx context.Context, sh Share, username string) AccessLevel {
	in := func(list []string) bool {
		return slices.ContainsFunc(list, func(entry string) bool {
			group, isGroup := strings.CutPrefix(entry, "@")
			if !isGroup {
				return strings.EqualFold(entry, username)
			}
			return inUnixGroup(ctx, group, username)
		})
	}
	switch {
	case !sh.Enabled, len(sh.ValidUsers) > 0 && !in(sh.ValidUsers) && !(sh.Guest && username == sh.GuestAccount):
		return NoAccess
	case in(sh.WriteUsers):
		return WriteAccess
	case sh.ReadOnly || in(sh.ReadUsers):
		return ReadAccess
	}
	return WriteAccess
}

func inUnixGroup(ctx context.Context, group, username string) bool {
	g, ok, err := lookupGroup(ctx, group)
	if err != nil || !ok {
		return false
	}
	if slices.Contains(g.Members, username) {
		return true
	}
	u, err := user.Lookup(username) // the primary group lists no members
	return err == nil && u.Gid == strconv.Itoa(g.GID)
}
