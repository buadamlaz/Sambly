package samba

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Group is a Unix group -- this deployment has no Active Directory/domain
// membership (see the winbind decision in samba_handlers.go), so "@group"
// entries in smb.conf resolve to ordinary Unix groups, not a separate
// Samba group database.
type Group struct {
	Name    string
	GID     int
	Members []string
}

// ErrGroupIsPrimary: some account has it as its main group.
var ErrGroupIsPrimary = errors.New("samba: group is a user's primary group")

// ErrGroupExists: groupadd found the name taken.
var ErrGroupExists = errors.New("samba: group already exists")

// minRegularGID excludes Debian/Ubuntu's system groups (adm, sudo,
// systemd-journal, ...) so this only lists groups a human created for
// their own use -- the ones actually meaningful to pick from when
// granting share access. Adjust here if a distro's convention differs.
const minRegularGID = 1000

// nobodyID is "nobody"/"nogroup", far above the system range but not a
// person either.
const nobodyID = 65534

// ListGroups reads `getent group`, which merges /etc/group with any
// configured NSS sources -- read-only.
func ListGroups(ctx context.Context) ([]Group, error) {
	out, code, err := run(ctx, defaultTimeout, "getent", "group")
	if err == nil && code != 0 {
		return nil, fmt.Errorf("samba: getent group exited %d: %s", code, strings.TrimSpace(out))
	}
	if err == ErrNotInstalled {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var groups []Group
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 4)
		if len(parts) < 3 {
			continue
		}
		gid, err := strconv.Atoi(parts[2])
		if err != nil || gid < minRegularGID {
			continue
		}
		// "nogroup" is Debian/Ubuntu's own unprivileged catch-all (the
		// group half of "nobody"), traditionally given a deliberately
		// huge GID (65534) specifically to stay out of any real
		// allocation range -- which is exactly what lets it slip past
		// the >=1000 check above meant to exclude system groups. It's
		// not something an admin creates or manages, so it doesn't
		// belong here either.
		if parts[0] == "nogroup" {
			continue
		}
		// Sambly's own per-share filesystem-ownership groups (see
		// ForceGroupName in ownership.go) are an internal implementation
		// detail, not something an admin manages directly -- they never
		// appear here, in the Groups screen, or in any user's "member of"
		// list (UsersView.vue derives that client-side from this same
		// list). Real OS-level membership is untouched; only listing is
		// filtered, so share access control keeps working exactly as
		// before. A single-group lookup (lookupGroup in ownership.go)
		// bypasses this list entirely and still sees them, which is what
		// a future Share Details "internal group" reference would use.
		if IsShareGroup(parts[0]) {
			continue
		}
		// Always a non-nil slice: encoding/json renders a nil []string as
		// `null`, and a plain JS consumer calling .length or .includes on
		// that null throws -- exactly what silently broke the Groups tab
		// for every group with no explicit member list (a group's primary
		// members, e.g. a user's own private group, don't appear in this
		// field at all, so `null` here is the common case, not an edge one).
		members := []string{}
		if len(parts) == 4 && parts[3] != "" {
			members = strings.Split(parts[3], ",")
		}
		groups = append(groups, Group{Name: parts[0], GID: gid, Members: members})
	}
	return groups, nil
}

// CreateGroup creates a plain Unix group via `groupadd`, with no explicit
// GID -- the system assigns the next available one, which on Debian/
// Ubuntu's default login.defs falls in the same >=1000 range ListGroups
// already filters to, so a freshly created group shows up as a normal,
// pickable group immediately. Returns the GID the system assigned, read
// back via `getent group <name>`, so the caller can show it without
// requiring the client to reload the whole group list.
func CreateGroup(ctx context.Context, name string) (int, error) {
	if !ValidUnixName(name) {
		return 0, fmt.Errorf("samba: invalid group name %q", name)
	}
	out, code, err := run(ctx, defaultTimeout, "groupadd", name)
	if err != nil {
		return 0, err
	}
	if code == 9 {
		return 0, ErrGroupExists
	}
	if code != 0 {
		return 0, fmt.Errorf("samba: groupadd exited %d: %s", code, strings.TrimSpace(out))
	}
	return lookupGroupGID(ctx, name)
}

// lookupGroupGID reads a single group's GID via `getent group <name>`,
// cheaper than ListGroups when the caller only needs one entry.
func lookupGroupGID(ctx context.Context, name string) (int, error) {
	out, code, err := run(ctx, defaultTimeout, "getent", "group", name)
	if err != nil {
		return 0, err
	}
	if code != 0 {
		return 0, fmt.Errorf("samba: getent group %s exited %d", name, code)
	}
	parts := strings.SplitN(strings.TrimSpace(out), ":", 4)
	if len(parts) < 3 {
		return 0, fmt.Errorf("samba: unexpected getent output for group %s", name)
	}
	gid, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, fmt.Errorf("samba: parsing gid for group %s: %w", name, err)
	}
	return gid, nil
}

// DeleteGroup removes a Unix group via `groupdel`. Re-checks the group is
// a regular one (gid >= minRegularGID) itself rather than trusting the
// caller -- the same boundary ListGroups already enforces for display,
// so a system group (sudo, adm, ...) can never reach groupdel through
// this function no matter what the request asks for. groupdel itself
// refuses (nonzero exit, surfaced as an error) if the group is still
// any user's primary group; Sambly never makes a shared group anyone's
// primary group, so that only happens for a manually misconfigured
// system, and refusing is the correct outcome there too.
func DeleteGroup(ctx context.Context, name string) error {
	if !ValidUnixName(name) {
		return fmt.Errorf("samba: invalid group name %q", name)
	}
	groups, err := ListGroups(ctx)
	if err != nil {
		return err
	}
	found := false
	for _, g := range groups {
		if g.Name == name {
			found = true
			break
		}
	}
	if !found {
		if _, ok, err := lookupGroup(ctx, name); err == nil && !ok {
			return ErrNoSuchGroup
		}
		return ErrProtected
	}
	out, code, err := run(ctx, defaultTimeout, "groupdel", name)
	if err != nil {
		return err
	}
	if code == 8 {
		return ErrGroupIsPrimary
	}
	if code != 0 {
		return fmt.Errorf("samba: groupdel exited %d: %s", code, strings.TrimSpace(out))
	}
	return nil
}

// IsShareGroup reports a name reserved for the groups Sambly makes for its
// shares (see ForceGroupName).
func IsShareGroup(name string) bool { return strings.HasPrefix(name, forceGroupPrefix) }
