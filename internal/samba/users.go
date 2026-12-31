package samba

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// User is a Samba account as recorded in passdb -- never a Linux login
// account. Sambly never sees or sets its password.
type User struct {
	Username        string
	Enabled         bool
	PasswordLastSet time.Time // zero if pdbedit reported none, or it couldn't be parsed
}

// parsePdbeditTime parses pdbedit -v's own timestamp rendering (e.g.
// "Wed, 06 Aug 2025 09:12:33 UTC", matching Go's time.RFC1123 layout
// exactly) into a real time.Time, so the frontend can display it in
// whatever date/time format the admin has chosen (Settings > General)
// instead of a fixed string baked in by an external command. "0" and "never" are
// pdbedit's own way of saying the field was never set.
func parsePdbeditTime(v string) time.Time {
	v = strings.TrimSpace(v)
	if v == "" || v == "0" || strings.EqualFold(v, "never") {
		return time.Time{}
	}
	// Numeric offset first: see ctimeLayouts.
	for _, layout := range []string{"Mon, 02 Jan 2006 15:04:05 -07", time.RFC1123Z, time.RFC1123} {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// ListUsers reads every Samba account via `pdbedit -L -v`, which prints
// one verbose record per user. This is read-only.
func ListUsers(ctx context.Context) ([]User, error) {
	out, code, err := run(ctx, defaultTimeout, "pdbedit", "-L", "-v")
	if err == ErrNotInstalled {
		if _, lookErr := exec.LookPath("smbd"); lookErr != nil {
			return nil, nil // no Samba, no users
		}
	}
	if err != nil {
		return nil, err
	}
	if code != 0 {
		// Never "no users": a new password would then replace an existing
		// user's. An empty database is not a failure (exit code 0).
		return nil, fmt.Errorf("samba: pdbedit exited %d: %s", code, strings.TrimSpace(out))
	}

	var users []User
	var cur *User
	for _, line := range strings.Split(out, "\n") {
		if name, ok := fieldValue(line, "Unix username:"); ok {
			if cur != nil {
				users = append(users, *cur)
			}
			cur = &User{Username: name, Enabled: true}
			continue
		}
		if cur == nil {
			continue
		}
		if flags, ok := fieldValue(line, "Account Flags:"); ok {
			cur.Enabled = !strings.Contains(flags, "D")
			continue
		}
		if v, ok := fieldValue(line, "Password last set:"); ok {
			cur.PasswordLastSet = parsePdbeditTime(v)
		}
	}
	if cur != nil {
		users = append(users, *cur)
	}
	return users, nil
}

// mustExist returns ErrNoSuchUser if Samba has no user of this name.
func mustExist(ctx context.Context, username string) error {
	users, err := ListUsers(ctx)
	if err == nil && !slices.ContainsFunc(users, func(u User) bool { return u.Username == username }) {
		err = ErrNoSuchUser
	}
	return err
}

// SetUserEnabled toggles a Samba account via `smbpasswd -e`/`-d`. It
// never touches the account's password.
func SetUserEnabled(ctx context.Context, username string, enabled bool) error {
	if !ValidUnixName(username) {
		return fmt.Errorf("samba: invalid username %q", username)
	}
	if err := mustExist(ctx, username); err != nil {
		return err
	}
	flag := "-d"
	if enabled {
		flag = "-e"
	}
	out, code, err := run(ctx, defaultTimeout, "smbpasswd", flag, username)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("samba: smbpasswd %s %s exited %d: %s", flag, username, code, strings.TrimSpace(out))
	}
	return nil
}

// fieldValue reports whether line is a "Key:   value" record matching
// key (pdbedit pads keys with spaces before the colon it doesn't use, so
// this matches on the label text rather than column position).
func fieldValue(line, key string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, key) {
		return "", false
	}
	return strings.TrimSpace(trimmed[len(key):]), true
}
