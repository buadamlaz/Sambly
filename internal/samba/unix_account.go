package samba

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// UnixUserExists reports whether name is a known Unix account, via
// `getent passwd`. Used before creating a Sambly-managed account (must
// not collide with an existing one) and before any Unix-account
// operation that should only ever touch an account Sambly itself made.
func UnixUserExists(ctx context.Context, name string) (bool, error) {
	_, code, err := run(ctx, defaultTimeout, "getent", "passwd", name)
	if err == ErrNotInstalled {
		return false, err
	}
	if err != nil {
		return false, err
	}
	return code == 0, nil
}

// ErrNoSuchUser: there is no such account in Samba's user database.
var ErrNoSuchUser = errors.New("samba: no such user")

// ErrNoSuchGroup: there is no such Unix group.
var ErrNoSuchGroup = errors.New("samba: no such group")

// ErrProtected: a system account or group, which Sambly never changes.
var ErrProtected = errors.New("samba: system accounts and groups are not changed")

// RegularUnixUser reports whether name exists and is an ordinary account
// (uid in the range useradd gives to people), not root or a service.
func RegularUnixUser(ctx context.Context, name string) (bool, error) {
	out, code, err := run(ctx, defaultTimeout, "getent", "passwd", name)
	if err != nil || code != 0 {
		return false, err
	}
	parts := strings.Split(strings.TrimSpace(out), ":")
	if len(parts) < 3 {
		return false, fmt.Errorf("samba: unexpected getent output for user %s", name)
	}
	uid, err := strconv.Atoi(parts[2])
	return err == nil && uid >= minRegularGID && uid != nobodyID, nil
}

// checkMembershipChange allows changing only the groups ListGroups shows.
func checkMembershipChange(ctx context.Context, group string) error {
	groups, err := ListGroups(ctx)
	if err != nil {
		return err
	}
	for _, g := range groups {
		if g.Name == group {
			return nil
		}
	}
	if _, ok, err := lookupGroup(ctx, group); err == nil && !ok {
		return ErrNoSuchGroup
	}
	return ErrProtected
}

// ChangeGroupMember is the administrator-facing version of AddGroupMember/
// RemoveGroupMember: system groups (sudo, adm, ...) and Sambly's internal
// share groups are refused.
func ChangeGroupMember(ctx context.Context, group, username string, add bool) error {
	if err := checkMembershipChange(ctx, group); err != nil {
		return err
	}
	if add {
		return AddGroupMember(ctx, group, username)
	}
	return RemoveGroupMember(ctx, group, username)
}

// CreateUnixAccount creates a restricted, non-interactive Unix account
// for a Sambly-managed Samba user: no home directory, no login shell,
// so it can authenticate to Samba but never SSH in, get a desktop
// session, or hold sudo rights. Conceptually:
//
//	useradd -M -d /nonexistent -s /usr/sbin/nologin <name>
//
// Never call this for a name that already exists as a Unix account --
// check UnixUserExists first. The caller is responsible for recording
// that this account is Sambly-managed (internal/store.ManagedUserRepo)
// so it's the only kind Sambly will ever offer to delete later.
func CreateUnixAccount(ctx context.Context, name string) error {
	if !ValidUnixName(name) {
		return fmt.Errorf("samba: invalid username %q", name)
	}
	out, code, err := run(ctx, defaultTimeout, "useradd",
		"-M", "-d", "/nonexistent", "-s", "/usr/sbin/nologin",
		"-c", "Sambly-managed Samba account", name)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("samba: useradd exited %d: %s", code, strings.TrimSpace(out))
	}
	return nil
}

// DeleteUnixAccount removes a Unix account Sambly itself created.
// Deliberately never passes `-r`: a Sambly-managed account has no home
// directory or mail spool to remove, and this function must never be
// capable of deleting a filesystem user's data even by accident. Refuses
// system accounts (ErrProtected).
func DeleteUnixAccount(ctx context.Context, name string) error {
	if !ValidUnixName(name) {
		return fmt.Errorf("samba: invalid username %q", name)
	}
	if ok, err := RegularUnixUser(ctx, name); err != nil {
		return err
	} else if !ok {
		if exists, err := UnixUserExists(ctx, name); err == nil && !exists {
			return ErrNoSuchUser
		}
		return ErrProtected
	}
	out, code, err := run(ctx, defaultTimeout, "userdel", name)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("samba: userdel exited %d: %s", code, strings.TrimSpace(out))
	}
	return nil
}

// CreateSambaAuth bootstraps a Samba passdb entry for name via
// `smbpasswd -a -s` (script mode: reads the new password twice from
// stdin instead of a TTY prompt, so it never appears as a command-line
// argument visible in `ps` or in shell history). password is the real,
// administrator-chosen password for the new account -- Sambly holds it
// only in memory for the duration of this call and never logs, stores,
// or echoes it anywhere (see docs/SECURITY.md: "Samba user lifecycle").
// The account is left enabled: since the caller supplied a real,
// working password, there is no unknown-password state to protect
// against here (contrast with SetUserPassword, which leaves a disabled
// account disabled).
func CreateSambaAuth(ctx context.Context, name, password string) error {
	if !ValidUnixName(name) {
		return fmt.Errorf("samba: invalid username %q", name)
	}

	stdin := password + "\n" + password + "\n"

	_, code, err := runStdin(ctx, defaultTimeout, stdin, "smbpasswd", "-a", "-s", name)
	if err != nil {
		return err
	}
	if code != 0 {
		// Deliberately not including command output in the error: on some
		// Samba builds it echoes prompt text that could plausibly include
		// fragments of what was piped in.
		return fmt.Errorf("samba: smbpasswd -a exited %d", code)
	}

	return nil
}

// SetUserPassword resets an existing Samba user's passdb password via
// `smbpasswd -s` (script mode, no `-a`: the account must already exist).
// Run as root, this needs no knowledge of the old password -- the same
// privilege Sambly already requires for useradd/userdel/pdbedit. Safe to
// call for both Sambly-managed and externally managed accounts: it only
// ever touches the Samba passdb, never the Unix account. password is
// held only for the duration of this call and is never logged, stored,
// or returned -- audit log entries for this action record the actor and
// target username only, never the value (see docs/SECURITY.md).
func SetUserPassword(ctx context.Context, name, password string) error {
	if !ValidUnixName(name) {
		return fmt.Errorf("samba: invalid username %q", name)
	}

	// Setting a password as root also enables the account.
	users, err := ListUsers(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(users, func(u User) bool { return u.Username == name })
	if i < 0 {
		return ErrNoSuchUser
	}
	disabled := !users[i].Enabled

	stdin := password + "\n" + password + "\n"

	_, code, err := runStdin(ctx, defaultTimeout, stdin, "smbpasswd", "-s", name)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("samba: smbpasswd exited %d", code)
	}
	if disabled {
		return SetUserEnabled(ctx, name, false)
	}
	return nil
}

// DeleteSambaAuth removes name's Samba passdb entry. This does not touch
// the Unix account either way -- safe to call for both Sambly-managed
// and imported/existing users, and always the first of the two delete
// steps (see docs/SECURITY.md: "Samba user lifecycle").
func DeleteSambaAuth(ctx context.Context, name string) error {
	if !ValidUnixName(name) {
		return fmt.Errorf("samba: invalid username %q", name)
	}
	if err := mustExist(ctx, name); err != nil {
		return err
	}
	// Not "smbpasswd -x": that fails once the Unix account is gone.
	out, code, err := run(ctx, defaultTimeout, "pdbedit", "-x", "-u", name)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("samba: pdbedit -x exited %d: %s", code, strings.TrimSpace(out))
	}
	return nil
}

// AddGroupMember adds username to group with `usermod -aG` (append),
// never plain `-G`, which replaces a user's entire supplementary group
// list -- that footgun would silently drop unrelated group memberships.
func AddGroupMember(ctx context.Context, group, username string) error {
	if !ValidUnixName(group) || !ValidUnixName(username) {
		return fmt.Errorf("samba: invalid group %q or username %q", group, username)
	}
	out, code, err := run(ctx, defaultTimeout, "usermod", "-aG", group, username)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("samba: usermod -aG exited %d: %s", code, strings.TrimSpace(out))
	}
	return nil
}

// RemoveGroupMember removes username from exactly one group via
// `gpasswd -d`, which targets that single membership and never touches
// any other group the user belongs to.
func RemoveGroupMember(ctx context.Context, group, username string) error {
	if !ValidUnixName(group) || !ValidUnixName(username) {
		return fmt.Errorf("samba: invalid group %q or username %q", group, username)
	}
	out, code, err := run(ctx, defaultTimeout, "gpasswd", "-d", username, group)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("samba: gpasswd -d exited %d: %s", code, strings.TrimSpace(out))
	}
	return nil
}
