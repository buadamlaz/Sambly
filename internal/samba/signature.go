package samba

import (
	_ "embed"
	"regexp"
	"strings"
)

// confHeader is the Sambly banner at the top of every smb.conf Sambly
// writes.
//
//go:embed conf_header.txt
var confHeader string

const (
	globalSettingsLine = "#======================= Global Settings ======================="
	sharesLine         = "#======================= Shares ======================="
)

// sharesLinePattern also matches the distribution's own "Share
// Definitions" heading, which sharesLine replaces.
var sharesLinePattern = regexp.MustCompile(`(?i)^\s*#\s*=+\s*(shares?|share definitions)\s*=+\s*$`)

// ApplySignature gives content the canonical top of file: the banner, one
// blank line, the "Global Settings" line, one blank line, then the first
// section. Whatever comments and blank lines were up there before (a
// damaged or missing banner, the distribution's own introduction) are
// replaced. Everything from the first [section] on is left byte for byte
// as it was, except for the "Shares" heading after [global] (see
// placeSharesLine).
//
// Real settings are never dropped: Samba treats a "key = value" line
// above the first section as [global], so those are kept, in order, right
// after the Global Settings line.
//
// A top that contains something like a malformed section header is left
// untouched.
//
// WriteShareConfig runs this on every write, so the top of the file
// repairs itself whichever screen saved it. It is idempotent.
func ApplySignature(content string) string {
	blocks := splitBlocks(content)
	for _, line := range blocks[0].raw {
		if strings.HasPrefix(strings.TrimSpace(line), "[") {
			// Looks like a section header splitBlocks did not recognize.
			// Rewriting the top would drop it and turn its settings into
			// global ones, so leave the file alone.
			return content
		}
	}

	lines := strings.Split(strings.TrimRight(confHeader, "\r\n"), "\n")
	lines = append(lines, "", globalSettingsLine, "")
	if kept := preambleSettings(blocks[0].raw); len(kept) > 0 {
		lines = append(append(lines, kept...), "")
	}
	blocks[0].raw = lines
	placeSharesLine(blocks)
	return joinBlocks(blocks)
}

// placeSharesLine separates [global] from what follows with the "Shares"
// heading, one blank line on each side. Without any section after
// [global] there is no heading. A file that doesn't start with [global] is
// left alone: the heading would say something untrue there.
func placeSharesLine(blocks []confBlock) {
	if len(blocks) < 2 || !strings.EqualFold(blocks[1].name, "global") {
		return
	}
	at := -1 // where an existing heading stands in [global]
	for i := 1; i < len(blocks); i++ {
		var kept []string
		for _, line := range blocks[i].raw {
			if sharesLinePattern.MatchString(line) {
				if i == 1 && at < 0 {
					at = len(kept)
				}
				continue
			}
			kept = append(kept, line)
		}
		blocks[i].raw = kept
	}
	raw := blocks[1].raw

	// The last setting (or the header); a heading above it is misplaced.
	last := lastSetting(raw)
	if at < last {
		// No usable heading yet. A comment standing directly on the next
		// section's header describes that section and stays with it.
		at = len(raw)
		for at > last && strings.TrimSpace(raw[at-1]) != "" {
			at--
		}
	}
	before, after := trimTrailingBlankLines(raw[:at:at]), raw[at:]
	for len(after) > 0 && strings.TrimSpace(after[0]) == "" {
		after = after[1:]
	}
	if len(blocks) == 2 {
		if len(after) == 0 {
			after = []string{""} // the file's final newline
		}
		blocks[1].raw = append(before, after...)
		return
	}
	blocks[1].raw = append(append(before, "", sharesLine, ""), after...)
}

// lastSetting is the index just past a block's last setting or header.
func lastSetting(raw []string) int {
	n, last := 0, 0
	for _, st := range parseStatements(raw) {
		n += len(st.lines)
		if first := strings.TrimSpace(st.lines[0]); first != "" && first[0] != '#' && first[0] != ';' {
			last = n
		}
	}
	return last
}

// preambleSettings returns the setting lines among raw, including the
// continuation lines of a setting that ends in a backslash.
func preambleSettings(raw []string) []string {
	var kept []string
	continued := false
	for _, line := range raw {
		trimmed := strings.TrimSpace(line)
		isSetting := strings.Contains(trimmed, "=") && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, ";")
		if !continued && !isSetting {
			continue
		}
		kept = append(kept, line)
		continued = strings.HasSuffix(trimmed, "\\")
	}
	return kept
}

// CleanComments removes every comment and stray blank line, except the
// Sambly banner, which is put back if it is missing or damaged. Settings
// stay as they are written, with one blank line between sections. Settings
// switched off with ";" are comments too and go as well, which is why this
// only ever runs when the administrator asks for it.
func CleanComments(content string) string {
	blocks := splitBlocks(ApplySignature(content))
	for i := range blocks {
		if i == 0 {
			continue // the banner, or a top ApplySignature didn't dare touch
		}
		var raw []string
		for _, st := range parseStatements(blocks[i].raw) {
			first := strings.TrimSpace(st.lines[0])
			if first == "" || first[0] == '#' || first[0] == ';' {
				continue
			}
			for _, l := range st.lines {
				raw = append(raw, strings.TrimRight(l, " \t\r"))
			}
		}
		if m := sectionHeaderPattern.FindStringSubmatch(raw[0]); m != nil && m[2] != "" {
			raw[0] = "[" + m[1] + "]"
		}
		blocks[i].raw = append(raw, "") // the gap, or the final newline
	}
	placeSharesLine(blocks)
	return joinBlocks(blocks)
}
