package samba

import "regexp"

// unixNamePattern follows useradd's default NAME_REGEX: it rejects a
// leading dash (which some tools would otherwise parse as a flag) and
// anything outside a conservative Unix account/group name charset.
var unixNamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

func ValidUnixName(s string) bool {
	return unixNamePattern.MatchString(s)
}
