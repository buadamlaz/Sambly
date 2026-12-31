package samba

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// forceGroupPrefix namespaces every Sambly-managed Unix group so it's
// obviously distinct, at a glance (`getent group`, `id`, ...), from a
// group an admin created and manages themselves.
const forceGroupPrefix = "smbly_"

// ForceGroupName derives the Unix group Sambly uses to own a share's
// root directory and to `force group` that share to, as a pure,
// deterministic function of the share's own name -- the same name
// always maps to the same group, so this never needs to be persisted
// anywhere or read back out of smb.conf; renderShare (the `force
// group` line) and EnsureShareGroup (the membership sync) each call this independently and always agree.
func ForceGroupName(shareName string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(shareName)))
	return forceGroupPrefix + hex.EncodeToString(sum[:])[:10]
}

// lookupGroup reads one group's full entry (name, GID, members) via
// `getent group <name>`, ok=false if no such group exists (as opposed
// to a real exec failure, which is returned as an error) -- a sibling
// of lookupGroupGID for callers that also need the member list.
func lookupGroup(ctx context.Context, name string) (Group, bool, error) {
	out, code, err := run(ctx, defaultTimeout, "getent", "group", name)
	if err != nil {
		return Group{}, false, err
	}
	if code != 0 {
		return Group{}, false, nil
	}
	parts := strings.SplitN(strings.TrimSpace(out), ":", 4)
	if len(parts) < 3 {
		return Group{}, false, fmt.Errorf("samba: unexpected getent output for group %s", name)
	}
	gid, err := parseGID(parts[2])
	if err != nil {
		return Group{}, false, err
	}
	members := []string{}
	if len(parts) == 4 && parts[3] != "" {
		members = strings.Split(parts[3], ",")
	}
	return Group{Name: parts[0], GID: gid, Members: members}, true, nil
}

func parseGID(s string) (int, error) {
	var gid int
	_, err := fmt.Sscanf(s, "%d", &gid)
	return gid, err
}

// ensureGroupExists creates group via CreateGroup unless it already
// exists -- CreateGroup's own `groupadd` fails outright on an existing
// name, so every share save (not just the first) needs this to stay
// idempotent.
//
// path is the share's directory. If the group was deleted with an earlier
// share, everything in there still carries its number: the new group gets
// the same one, or its members couldn't open any of it.
func ensureGroupExists(ctx context.Context, group, path string) error {
	_, ok, err := lookupGroup(ctx, group)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	if gid, ok := orphanGID(ctx, path); ok {
		if _, code, err := run(ctx, defaultTimeout, "groupadd", "-g", strconv.Itoa(gid), group); err == nil && code == 0 {
			return nil
		}
	}
	_, err = CreateGroup(ctx, group)
	return err
}

// orphanGID returns the group number of the directory at path if no group
// has it any more.
func orphanGID(ctx context.Context, path string) (int, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return 0, false
	}
	gid, err := fileGID(info)
	if err != nil || gid < minRegularGID || gid == nobodyID {
		return 0, false
	}
	_, code, err := run(ctx, defaultTimeout, "getent", "group", strconv.Itoa(gid))
	return gid, err == nil && code == 2 // 2: not found
}

// MemberExists reports whether a "valid users" entry names a user or, as
// "@name", a group this server has. If that can't be found out it says yes.
func MemberExists(ctx context.Context, entry string) bool {
	db, name := "passwd", entry
	if g, ok := strings.CutPrefix(entry, "@"); ok {
		db, name = "group", g
	}
	_, code, err := run(ctx, defaultTimeout, "getent", db, name)
	return err != nil || code == 0
}

// resolveShareMembers is everyone who should end up in a share's
// Sambly-managed filesystem group: every individually-named entry in
// ValidUsers/ReadUsers/WriteUsers (ReadUsers/WriteUsers are already a
// subset of ValidUsers by the time a Share reaches here -- see
// shareRequest.validate -- unioning them again is harmless, not
// load-bearing), plus every *current* member of any `@group` ValidUsers
// references. That last part is a read-only lookup: an admin's own
// group (reused across other shares, or for anything outside Sambly
// entirely) is never written to here, only consulted, so managing one
// share's filesystem access can never silently change what that group
// means anywhere else.
func resolveShareMembers(ctx context.Context, sh Share) ([]string, error) {
	set := map[string]bool{}
	add := func(u string) {
		if u != "" {
			set[u] = true
		}
	}
	for _, u := range sh.ValidUsers {
		add(u)
	}
	for _, u := range sh.ReadUsers {
		add(u)
	}
	for _, u := range sh.WriteUsers {
		add(u)
	}

	var members []string
	for u := range set {
		groupName, isGroup := strings.CutPrefix(u, "@")
		if !isGroup {
			// One that is gone from the server can't be in a group.
			if MemberExists(ctx, u) {
				members = append(members, u)
			}
			continue
		}
		g, ok, err := lookupGroup(ctx, groupName)
		if err != nil {
			return nil, err
		}
		if ok {
			members = append(members, g.Members...)
		}
	}
	return dedupeStrings(members), nil
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// syncGroupMembership makes group's actual membership match desired
// exactly -- adding anyone missing, removing anyone no longer entitled
// (someone taken off a share's access list must also lose the
// filesystem access this group grants, not just keep it forever).
func syncGroupMembership(ctx context.Context, group string, desired []string) error {
	g, ok, err := lookupGroup(ctx, group)
	if err != nil {
		return err
	}
	current := map[string]bool{}
	if ok {
		for _, m := range g.Members {
			current[m] = true
		}
	}
	want := map[string]bool{}
	for _, u := range desired {
		want[u] = true
		if !current[u] {
			if err := AddGroupMember(ctx, group, u); err != nil {
				return err
			}
		}
	}
	for m := range current {
		if !want[m] {
			if err := RemoveGroupMember(ctx, group, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// DeleteShareGroup removes shareName's force-ownership group (see
// ForceGroupName) when the share itself is deleted -- the group's whole
// lifecycle is tied to the share's, never to its backing directory (which
// deliberately survives share deletion; see docs/SECURITY.md). A no-op,
// not an error, if the group was never created (e.g. a share that
// predates EnsureShareGroup ever running against it) or has already
// been removed.
//
// This is never reachable through the general-purpose admin group API
// (DeleteGroup) -- ListGroups already excludes every smbly_-prefixed
// group from what an admin can even see or target, so that path refuses
// on its own. There is also no "is this group still used by another
// share" check here: ForceGroupName is a pure function of the share's
// own name, smb.conf never allows two shares to share one name, so no
// other currently-existing share can ever compute to the same group.
func DeleteShareGroup(ctx context.Context, shareName string) error {
	group := ForceGroupName(shareName)
	_, ok, err := lookupGroup(ctx, group)
	if err != nil {
		return fmt.Errorf("samba: checking share group %s: %w", group, err)
	}
	if !ok {
		return nil
	}
	out, code, err := run(ctx, defaultTimeout, "groupdel", group)
	if err != nil {
		return fmt.Errorf("samba: deleting share group %s: %w", group, err)
	}
	if code != 0 {
		return fmt.Errorf("samba: groupdel %s exited %d: %s", group, code, strings.TrimSpace(out))
	}
	return nil
}

// EnsureShareGroup creates a share's own group if needed and gives it
// exactly the members entitled to the share. It returns the group's gid.
//
// Together with PrepareShareRoot it makes a share's root directory's Unix group
// ownership match what its Samba-level access control
// (ValidUsers/ReadUsers/WriteUsers) actually promises. `valid users =
// @group`/individual names alone only gate who Samba lets connect --
// the filesystem still decides whether the resulting operations
// succeed, and stays whatever it already was (commonly root:root, the
// directory's creator) unless something explicitly changes it. This
// was a real, confirmed production outage: a share's directory kept
// its creator's ownership forever, so `valid users` granted access
// Samba would allow but the OS would refuse.
//
// A dedicated, Sambly-managed group (ForceGroupName(sh.Name)) is
// created if needed and its membership resynced on every call to
// resolveShareMembers's result -- never an admin's own existing group,
// which this only ever reads from (see resolveShareMembers). The
// share's root directory is then chowned to that group (its owning
// user is left untouched). Pair with renderShare's `force group` line
// and PrepareShareRoot's setgid bit: together they mean every file
// created through the share -- or, as a backstop, by anything else
// with access to the path outside Samba entirely -- ends up owned by
// the right group automatically, not just the directory itself.
func EnsureShareGroup(ctx context.Context, sh Share) (int, error) {
	group := ForceGroupName(sh.Name)
	if err := ensureGroupExists(ctx, group, cleanUnixPath(sh.Path)); err != nil {
		return 0, fmt.Errorf("samba: ensuring share group %s: %w", group, err)
	}
	members, err := resolveShareMembers(ctx, sh)
	if err != nil {
		return 0, fmt.Errorf("samba: resolving share members: %w", err)
	}
	if err := syncGroupMembership(ctx, group, members); err != nil {
		return 0, fmt.Errorf("samba: syncing share group membership: %w", err)
	}
	gid, err := lookupGroupGID(ctx, group)
	if err != nil {
		return 0, fmt.Errorf("samba: looking up share group gid: %w", err)
	}
	return gid, nil
}

// RepairShares gives every share in content that is Sambly's (its "force
// group" is the one Sambly names after it) its group and folder rights
// again. A restored or pasted smb.conf can bring back a share whose group
// was deleted with it, and smbd refuses such a share altogether. Folders
// aren't created. It returns the shares that couldn't be repaired.
func RepairShares(ctx context.Context, content string, allowedDirs []string) (failed []string, errs error) {
	auditAll, guest := FileAuditAll(content), guestAccountOf(content)
	for _, b := range splitBlocks(content) {
		if b.name == "" || isReservedSection(b.name) || parseDirectives(b.raw)["force group"] != ForceGroupName(b.name) {
			continue
		}
		sh := parseShare(b, guest, auditAll)
		gid, err := EnsureShareGroup(ctx, sh)
		if info, statErr := os.Lstat(sh.Path); err == nil && statErr == nil {
			was, gidErr := fileGID(info)
			var root ShareRoot
			root, err = PrepareShareRoot(sh.Path, sh.Mode, gid, allowedDirs)
			if err == nil && gidErr == nil && was != gid && !root.Untouched {
				err = regroup(sh.Path, was, gid)
			}
		}
		if err != nil {
			failed, errs = append(failed, sh.Name), errors.Join(errs, fmt.Errorf("%s: %w", sh.Name, err))
		}
	}
	return failed, errs
}

// regroup gives everything below dir that belongs to group from to group to:
// the files of a share whose group had to be made anew under another number.
func regroup(dir string, from, to int) error {
	root, err := os.OpenRoot(cleanUnixPath(dir))
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil || p == "." {
			return nil // gone meanwhile, or the folder itself
		}
		if gid, err := fileGID(info); err != nil || gid != from {
			return nil
		}
		if err := root.Lchown(p, -1, to); err != nil && !os.IsNotExist(err) {
			return err
		}
		// chown may have cleared a directory's setgid bit.
		if info.IsDir() && info.Mode()&os.ModeSetgid != 0 {
			return root.Chmod(p, info.Mode())
		}
		return nil
	})
}
