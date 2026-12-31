package httpserver

import (
	"unicode"
	"unicode/utf8"
)

// minPasswordLength holds for every password set in Sambly: the
// administrator's and the Samba users'.
const minPasswordLength = 8

// validPasswordStrength enforces the console/admin password policy: at
// least minPasswordLength characters, at least one uppercase letter, one
// lowercase letter, and one character that is neither a letter nor a
// digit. Applied identically to first-run setup's admin account
// (handleSetupAdmin) and the Profile screen's own password change
// (handleChangePassword) -- one shared rule, never two that could drift
// apart. This governs only the Sambly application account; Samba/
// smbpasswd accounts have their own, separate password handling.
func validPasswordStrength(password string) bool {
	if utf8.RuneCountInString(password) < minPasswordLength {
		return false
	}
	var hasUpper, hasLower, hasSpecial bool
	for _, r := range password {
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			hasLower = true
		case unicode.IsDigit(r):
			// digit -- neither a case letter nor a special character
		default:
			hasSpecial = true
		}
	}
	return hasUpper && hasLower && hasSpecial
}

// ValidAdminPassword and ValidAdminName are the same rules for the command
// line (cmd/sambly/admin.go).
func ValidAdminPassword(p string) bool {
	return len(p) <= maxCredentialLen && validPasswordStrength(p)
}

func ValidAdminName(s string) bool { return validUsername(s) }

// validUsername enforces a conservative charset for the Sambly
// application account name (distinct from Samba usernames, which have
// their own separate validation, samba.ValidUnixName): letters, digits,
// dot, underscore, hyphen, 3-64 chars.
func validUsername(s string) bool {
	if len(s) < 3 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}
