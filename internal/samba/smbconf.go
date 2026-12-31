package samba

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// shareNamePattern is deliberately more permissive than ValidUnixName: a
// Samba share name is what Windows/macOS/Linux clients see and mount
// (\\host\Name), not a Unix account or group name, so mixed case is
// normal and expected -- matches the wizard's own validation.
var shareNamePattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,31}$`)

func ValidShareName(s string) bool {
	return shareNamePattern.MatchString(s)
}

// shareModePattern is 3 or 4 octal digits (0-7) -- owner/group/other
// read-write-execute, with an optional leading digit for setgid and sticky that Sambly never sets itself but tolerates on an existing,
// externally-configured share.
var shareModePattern = regexp.MustCompile(`^[0-3]?[0-7]{3}$`)

func ValidShareMode(s string) bool {
	return shareModePattern.MatchString(s)
}

// reservedSections are smb.conf sections that are never a Sambly-
// manageable share (smb.conf(5)), matched case-insensitively.
var reservedSections = map[string]bool{
	"global": true, "homes": true, "printers": true, "print$": true,
	"netlogon": true, "profiles": true,
}

func isReservedSection(name string) bool {
	return reservedSections[strings.ToLower(name)]
}

// IsReservedShareName reports whether name collides with a smb.conf
// section Sambly must never treat as a manageable share (exported so
// the HTTP handler can reject a create/rename attempt with a clear
// error before ever touching the file).
func IsReservedShareName(name string) bool {
	return isReservedSection(name)
}

// CleanSharePath normalizes a Unix-style absolute path the same way
// PathAllowed does internally, so the value Sambly stores and displays
// is never something like "/mnt/storage//projects/" just because that's
// what an admin happened to type.
func CleanSharePath(p string) string {
	return cleanUnixPath(p)
}

// Share is Sambly's view of one smb.conf share section. A setting
// an admin added by hand that has no field here is carried along in Extra.
// See docs/SECURITY.md: "Share management."
type Share struct {
	Name       string
	Path       string
	Comment    string
	Enabled    bool     // `available` -- Samba defaults to yes when absent
	Browseable bool     // default yes
	ReadOnly   bool     // default yes -- Samba's own default, not Sambly's
	Guest      bool     // default no
	ValidUsers []string // raw entries; a "@name" entry is a group
	// ReadUsers/WriteUsers narrow individual valid_users entries away from
	// the share's blanket ReadOnly default ("read list"/"write list" in
	// smb.conf) -- e.g. a writable share (ReadOnly=false) where one member
	// is nonetheless restricted to read-only goes in ReadUsers, and a
	// read-only share (ReadOnly=true) where one member is granted an
	// exception goes in WriteUsers. Both are a subset of ValidUsers and
	// normally empty: they only exist for members whose access differs
	// from the blanket default.
	ReadUsers  []string
	WriteUsers []string
	Mode       string // directory mask, normalized 3-4 digit octal, e.g. "0770"
	// CreateMask is the limit for new files. Empty: the same as Mode.
	CreateMask string
	Recycle    bool
	Audit      bool
	Veto       bool
	// GuestAccount is the Unix account guests act as ([global] "guest
	// account"), filled in from the file it is read from or written to.
	GuestAccount string
	// Managed: Sambly made the share, or took over a folder for it, and looks
	// after the folder's group and mode ("force group" is ForceGroupName).
	Managed bool
	// ByHand: write no "force group"; the folder's rights are not Sambly's.
	ByHand bool
	// Reopen: connected clients get the last change only when they open the
	// share again.
	Reopen bool
	// OtherVFS lists the "vfs objects" modules that aren't Sambly's own two
	// (fruit, shadow_copy2, ...), in order: the share's, or [global]'s if it
	// has no list itself.
	OtherVFS []string
	// Kept holds values written by hand for settings renderShare otherwise
	// fills in itself. They are used as long as their switch stays on.
	Kept   map[string]string
	ownVFS bool // the block has a "vfs objects" line of its own
	// Rev identifies this exact version of the block, so an edit can't
	// overwrite one it has never seen.
	Rev string
	// Extra holds the block's settings Sambly has no field for, as
	// written. They survive an edit.
	Extra []string
}

const defaultGuestAccount = "nobody"

// shareParams are the settings renderShare writes itself; anything else in
// a block is Extra.
var shareParams = map[string]bool{
	"path": true, "comment": true, "available": true, "browseable": true, "read only": true, "guest ok": true,
	"valid users": true, "read list": true, "write list": true, "create mask": true, "directory mask": true,
	"force group": true, "vfs objects": true, "veto files": true,
	"full_audit:success": true, "recycle:directory_mode": true, "recycle:subdir_mode": true,
	"recycle:keeptree": true, "recycle:versions": true, "delete veto files": true,
}

// ---- smb.conf block parsing ----
//
// smb.conf is split into an ordered list of blocks -- the preamble
// before the first [section] header (comments only; rewritten on every
// save, see ApplySignature) and one block per subsequent [Name] section.
// Only a create/update/delete on a *specific* share's block ever
// regenerates that block's text; every other block's original text
// (byte for byte) is preserved, so anything an admin configured by hand
// outside Sambly's own shares -- global settings, homes, printers,
// shares Sambly was never asked to change -- survives untouched.

type confBlock struct {
	name string   // "" for the preamble
	raw  []string // original lines, header line included for non-preamble blocks
}

// Samba also accepts a comment after the closing bracket.
var sectionHeaderPattern = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*([;#].*)?$`)

func splitBlocks(content string) []confBlock {
	lines := strings.Split(content, "\n")
	blocks := []confBlock{{name: ""}}
	cur := &blocks[0]
	continued := false // the line before ends in a backslash: this one is part of it
	for _, line := range lines {
		m := sectionHeaderPattern.FindStringSubmatch(line)
		if continued {
			m = nil
		}
		t := strings.TrimSpace(line)
		continued = strings.HasSuffix(t, "\\") && (continued || t[0] != '#' && t[0] != ';')
		if m != nil {
			blocks = append(blocks, confBlock{name: strings.TrimSpace(m[1]), raw: []string{line}})
			cur = &blocks[len(blocks)-1]
			continue
		}
		cur.raw = append(cur.raw, line)
	}
	return blocks
}

func joinBlocks(blocks []confBlock) string {
	var lines []string
	for _, b := range blocks {
		lines = append(lines, b.raw...)
	}
	return strings.Join(lines, "\n")
}

// CountSections is how many [sections] content has.
func CountSections(content string) int { return len(splitBlocks(content)) - 1 }

// paramSynonyms maps every other spelling Samba accepts for a parameter
// Sambly reads or writes to the one Sambly uses. Keys are squeezed (see
// squeezeKey).
var paramSynonyms = map[string]string{
	"directory": "path", "browsable": "browseable", "public": "guest ok",
	"createmode": "create mask", "directorymode": "directory mask",
	"group": "force group", "vfsobject": "vfs objects",
	"allowhosts": "hosts allow", "debuglevel": "log level",
	"serverminprotocol": "min protocol", "serversmbencrypt": "smb encrypt",
	// These mean the opposite of "read only"; parseDirectives and
	// applyDirectiveLines take care of the value.
	"writeable": "read only", "writable": "read only", "writeok": "read only",
}

// canonicalParams are the names Sambly uses, by squeezed spelling.
var canonicalParams = func() map[string]string {
	out := map[string]string{}
	for _, k := range []string{
		"path", "comment", "available", "browseable", "read only", "guest ok", "valid users", "read list",
		"write list", "create mask", "directory mask", "force group", "vfs objects", "veto files",
		"workgroup", "netbios name", "server string", "min protocol", "server signing", "smb encrypt",
		"restrict anonymous", "interfaces", "bind interfaces only", "hosts allow", "log level", "max log size",
		"guest account", "config file", "config backend", "registry shares", "usershare path", "force user",
	} {
		out[squeezeKey(k)] = k
	}
	for k, v := range paramSynonyms {
		out[k] = v
	}
	return out
}()

// squeezeKey reduces a parameter name the way Samba compares them: case
// and any whitespace inside don't count.
func squeezeKey(k string) string {
	return strings.ToLower(strings.Join(strings.Fields(k), ""))
}

func canonicalKey(k string) (key string, inverted bool) {
	sq := squeezeKey(k)
	if c, ok := canonicalParams[sq]; ok {
		return c, c == "read only" && sq != "readonly"
	}
	return strings.ToLower(strings.Join(strings.Fields(k), " ")), false
}

// confStatement is one logical line of a block: a physical line plus the
// lines it continues on (a trailing backslash joins the next line).
type confStatement struct {
	lines    []string
	key      string // canonical; "" for a comment, blank line or header
	value    string
	inverted bool // written as "writeable"; value is still what was written
}

func parseStatements(raw []string) []confStatement {
	var out []confStatement
	for i := 0; i < len(raw); i++ {
		trimmed := strings.TrimSpace(raw[i])
		st := confStatement{lines: []string{raw[i]}}
		if trimmed == "" || strings.ContainsRune(";#[", rune(trimmed[0])) {
			out = append(out, st)
			continue
		}
		logical := trimmed
		for strings.HasSuffix(logical, "\\") {
			logical = strings.TrimSuffix(logical, "\\")
			if i+1 >= len(raw) {
				break
			}
			i++
			st.lines = append(st.lines, raw[i])
			logical += strings.TrimSpace(raw[i])
		}
		if key, value, ok := strings.Cut(logical, "="); ok {
			st.key, st.inverted = canonicalKey(key)
			st.value = strings.TrimSpace(value)
		}
		out = append(out, st)
	}
	return out
}

// parseDirectives reads the settings out of a block's body under their
// canonical names; the last one wins, as in Samba.
func parseDirectives(raw []string) map[string]string {
	out := map[string]string{}
	for _, st := range parseStatements(raw) {
		if st.key == "" {
			continue
		}
		v := st.value
		if st.inverted {
			v = yesNo(!DirectiveBool(v, false))
		}
		out[st.key] = v
	}
	return out
}

// DirectiveBool parses a single smb.conf-style boolean value ("yes"/"no"
// and the usual synonyms Samba also accepts), falling back to dflt for
// an absent or unrecognized value. Exported so callers outside this
// package (the global-config HTTP handler) can interpret a directive
// looked up via GlobalDirectives without duplicating this parsing.
func DirectiveBool(v string, dflt bool) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "yes", "true", "1", "on":
		return true
	case "no", "false", "0", "off":
		return false
	default:
		return dflt
	}
}

func directiveBool(d map[string]string, key string, dflt bool) bool {
	v, ok := d[key]
	if !ok {
		return dflt
	}
	return DirectiveBool(v, dflt)
}

// normalizeMode reduces whatever create/directory mask smb.conf had
// (e.g. "0770", "770", "0" for none) to a canonical 3-4 digit string
// with no leading-zero ambiguity, falling back to a safe owner+group
// default when nothing usable is present.
func normalizeMode(m string) string {
	m = strings.TrimSpace(m)
	if !shareModePattern.MatchString(m) {
		if len(m) > 4 {
			m = m[len(m)-4:]
		}
		if !shareModePattern.MatchString(m) {
			return "0770"
		}
	}
	return m
}

// auditAll: [global] audits every share, so the module alone on a share's
// line (see SyncFileAudit) is not the share's own choice.
func parseShare(b confBlock, guestAccount string, auditAll bool) Share {
	return shareOf(b, parseDirectives(b.raw), guestAccount, auditAll)
}

// shareOf reads a share whose settings, taken over ones included, are d.
func shareOf(b confBlock, d map[string]string, guestAccount string, auditAll bool) Share {
	mode := d["directory mask"]
	if mode == "" {
		mode = d["create mask"]
	}

	guest := directiveBool(d, "guest ok", false)
	var users []string
	for _, u := range splitList(d["valid users"]) {
		if guest && u == guestAccount {
			continue // put there by renderShare, not a member
		}
		users = append(users, u)
	}

	var extra []string
	for _, st := range parseStatements(b.raw) {
		if st.key != "" && !shareParams[st.key] {
			for _, l := range st.lines {
				extra = append(extra, strings.TrimSpace(l))
			}
		}
	}
	createMask := ""
	if d["create mask"] != "" {
		createMask = normalizeMode(d["create mask"])
	}

	modules := vfsModules(d["vfs objects"])
	kept := map[string]string{}
	for k := range keptParams {
		if v := d[k]; v != "" && !(k == "full_audit:success" && v == legacyFullAuditOps) {
			kept[k] = v
		}
	}
	rev := sha256.Sum256([]byte(strings.Join(trimTrailingBlankLines(b.raw), "\n")))
	return Share{
		Name:       b.name,
		Path:       d["path"],
		Comment:    d["comment"],
		Enabled:    directiveBool(d, "available", true),
		Browseable: directiveBool(d, "browseable", true),
		ReadOnly:   directiveBool(d, "read only", true),
		Guest:      guest,
		ValidUsers: users,
		ReadUsers:  splitList(d["read list"]),
		WriteUsers: splitList(d["write list"]),
		Mode:       normalizeMode(mode),
		Recycle:    hasModule(modules, "recycle"),
		Audit:      hasModule(modules, fullAuditModule) && (!auditAll || ownsFileAudit(d)),
		Veto:       d["veto files"] != "",
		CreateMask: createMask,
		Extra:      extra,
		OtherVFS:   foreignModules(modules),
		Kept:       kept,
		ownVFS:     len(modules) > 0,
		Rev:        hex.EncodeToString(rev[:8]),

		GuestAccount: guestAccount,
	}
}

var keptParams = map[string]bool{
	"veto files": true, "full_audit:success": true, "recycle:directory_mode": true, "recycle:subdir_mode": true,
	"recycle:keeptree": true, "recycle:versions": true, "delete veto files": true,
}

func foreignModules(modules []string) []string {
	return withoutModule(withoutModule(modules, "recycle"), fullAuditModule)
}

// inheritVFS fills in the modules a share gets from [global]: its own
// "vfs objects" line would replace that list, not add to it.
func inheritVFS(sh *Share, content string, own bool) {
	if !own {
		sh.OtherVFS = GlobalVFS(content)
	}
}

// GlobalVFS lists [global]'s "vfs objects" modules other than Sambly's own.
func GlobalVFS(content string) []string {
	return foreignModules(vfsModules(GlobalDirectives(content)["vfs objects"]))
}

// splitList splits a list the way Samba does: at blanks and commas, except in
// double quotes, which are dropped.
func splitList(v string) []string {
	var out []string
	var cur strings.Builder
	quoted := false
	for i := range len(v) { // bytes: the text may not be UTF-8
		if v[i] == '"' {
			quoted = !quoted
		} else if !quoted && (v[i] == ',' || v[i] == ' ' || v[i] == '\t') {
			if cur.Len() > 0 {
				out = append(out, cur.String())
			}
			cur.Reset()
		} else {
			cur.WriteByte(v[i])
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func joinList(list []string) string {
	out := make([]string, len(list))
	for i, v := range list {
		if out[i] = v; strings.ContainsAny(v, " ,\t") {
			out[i] = `"` + v + `"`
		}
	}
	return strings.Join(out, ", ")
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// renderShare regenerates a share's full block text from scratch --
// mirrors the wizard's own preview line for line, so
// what the admin sees in the "Review" step is exactly what gets
// written.
func renderShare(sh Share) []string {
	lines := []string{"[" + sh.Name + "]"}
	lines = append(lines, "   path = "+sh.Path)
	if sh.Comment != "" {
		lines = append(lines, "   comment = "+sh.Comment)
	}
	lines = append(lines, "   browseable = "+yesNo(sh.Browseable))
	lines = append(lines, "   read only = "+yesNo(sh.ReadOnly))
	if sh.Guest {
		lines = append(lines, "   guest ok = yes")
	}
	if !sh.Enabled {
		lines = append(lines, "   available = no")
	}
	// Without a "valid users" line everyone may connect. With one, guests
	// are refused unless the account they act as is on it.
	if len(sh.ValidUsers) > 0 {
		users := sh.ValidUsers
		if sh.Guest {
			users = append(append([]string{}, users...), sh.GuestAccount)
		}
		lines = append(lines, "   valid users = "+joinList(users))
	}
	if len(sh.ReadUsers) > 0 {
		lines = append(lines, "   read list = "+joinList(sh.ReadUsers))
	}
	if len(sh.WriteUsers) > 0 {
		lines = append(lines, "   write list = "+joinList(sh.WriteUsers))
	}

	mode := sh.Mode
	if mode == "" {
		mode = "0770"
	}
	last3 := mode[len(mode)-3:]
	createMask := sh.CreateMask
	if createMask == "" {
		createMask = last3
	}
	lines = append(lines, "   create mask = 0"+createMask[len(createMask)-3:])
	dirMask := mode
	if len(dirMask) != 4 {
		dirMask = "0" + last3
	}
	lines = append(lines, "   directory mask = "+dirMask)

	// force group makes every file/folder created *through this share*
	// belong to the same Sambly-managed group EnsureShareOwnership
	// chowns the share root to (ForceGroupName is a pure function of
	// sh.Name, so this line and that chown always agree without needing
	// to persist or read the group name back from anywhere) --
	// otherwise a file alice creates keeps her own primary group,
	// which another member with real access to the share may not
	// actually be able to read or write.
	if !sh.ByHand {
		lines = append(lines, "   force group = "+ForceGroupName(sh.Name))
	}

	line := func(key, value string) {
		if v := sh.Kept[key]; v != "" {
			value = v
		}
		lines = append(lines, "   "+key+" = "+value)
	}
	modules := sh.OtherVFS
	if sh.Recycle {
		modules = append([]string{"recycle"}, modules...)
	}
	if sh.Audit {
		modules = append(slices.Clone(modules), fullAuditModule)
	}
	if len(modules) > 0 && (sh.Recycle || sh.Audit || sh.ownVFS) {
		lines = append(lines, "   vfs objects = "+strings.Join(modules, " "))
	}
	if sh.Recycle {
		// The module creates the bin 0700 by default, as whoever deletes
		// something first: everyone else's deletions would then find it
		// closed and be gone for good.
		line("recycle:directory_mode", "0770")
		line("recycle:subdir_mode", "0770")
		line("recycle:keeptree", "yes")
		line("recycle:versions", "yes")
	}
	if sh.Audit {
		line("full_audit:success", FullAuditSuccessOps)
	}
	if sh.Veto {
		line("veto files", "/.DS_Store/Thumbs.db/")
		// Or a folder holding one that is already there can't be deleted.
		line("delete veto files", "yes")
	}
	for _, l := range sh.Extra {
		lines = append(lines, "   "+l)
	}
	return lines
}

// ListShares parses every non-reserved section out of smb.conf content
// -- including one an admin created by hand outside Sambly, exactly
// like ListUsers/ListGroups show accounts Sambly didn't create.
func ListShares(content string) []Share {
	guest, auditAll := guestAccountOf(content), FileAuditAll(content)
	blocks := splitBlocks(content)
	seen := map[string]bool{}
	var out []Share
	for _, b := range blocks {
		if b.name == "" || isReservedSection(b.name) || seen[strings.ToLower(b.name)] {
			continue
		}
		seen[strings.ToLower(b.name)] = true
		sh, _ := readShare(blocks, b.name, guest, auditAll)
		out = append(out, sh)
	}
	return out
}

func guestAccountOf(content string) string {
	if a := GlobalDirectives(content)["guest account"]; a != "" {
		return a
	}
	return defaultGuestAccount
}

// FindShare returns one share by name (case-insensitive, matching
// Samba's own section-name matching), or ok=false if none exists.
func FindShare(content, name string) (Share, bool) {
	return readShare(splitBlocks(content), name, guestAccountOf(content), FileAuditAll(content))
}

// trimTrailingBlankLines drops every trailing element of raw that's blank
// (or whitespace-only), returning how many were removed. A block's own
// trailing blank-string elements can mean two different things --
// genuine blank lines separating it from whatever used to follow, or
// simply the file's own single "ends with a newline" artifact -- but
// both look identical once parsed, so callers that care about the
// difference (see ApplyDeleteShare) restore exactly the count they need
// afterwards rather than trying to tell them apart here.
func trimTrailingBlankLines(raw []string) []string {
	i := len(raw)
	for i > 0 && strings.TrimSpace(raw[i-1]) == "" {
		i--
	}
	return raw[:i]
}

// ApplyCreateShare appends a new share block at the end of the file.
func ApplyCreateShare(content string, sh Share) string {
	blocks := splitBlocks(content)
	// Whatever was previously the last block may end with its own
	// trailing blank-string element or two -- most commonly just the
	// file's own "ends with a newline" artifact, but a real production
	// case confirmed it can also be a genuine leftover blank line (see
	// ApplyDeleteShare's own comment). Either way, the new share is about
	// to add its own single leading blank separator right after it, so
	// leaving those in place would double up into two or more blank
	// lines in a row instead of one.
	if n := len(blocks); n > 0 {
		blocks[n-1].raw = trimTrailingBlankLines(blocks[n-1].raw)
	}
	sh.GuestAccount = guestAccountOf(content)
	inheritVFS(&sh, content, false)
	raw := append([]string{""}, renderShare(sh)...)
	blocks = append(blocks, confBlock{name: sh.Name, raw: raw})
	return joinBlocks(blocks)
}

// ApplyDeleteShare removes a share's block entirely. ok is false if no
// such share exists.
func ApplyDeleteShare(content, name string) (string, bool) {
	for n := len(shareBlocks(splitBlocks(content), name)); n > 1; n-- {
		content, _ = deleteShareBlock(content, name)
	}
	return deleteShareBlock(content, name)
}

func deleteShareBlock(content, name string) (string, bool) {
	blocks := splitBlocks(content)
	idx := -1
	for i, b := range blocks {
		if b.name != "" && !isReservedSection(b.name) && strings.EqualFold(b.name, name) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return content, false
	}
	// The blank line separating this share from whatever precedes it is
	// stored as *that other block's own* trailing content, not this
	// one's -- splitBlocks attributes every line up to the next
	// [section] header to whichever block is still open, and a blank
	// line before this share's own header is no exception. Removing only
	// this block therefore leaves that separator behind as an orphaned
	// trailing blank line on the block before it -- confirmed as the
	// exact cause of smb.conf accumulating extra blank lines after
	// repeated share create/delete cycles (every deletion left one more
	// behind, forever). Always strip it back to nothing first, then
	// restore exactly one *only* if the deleted share was the last thing
	// in the file -- that one is the file's own "ends with a newline"
	// convention, not a blank line, and a plain strip would silently
	// drop the file's final newline. Deleting a share with another one
	// still following it needs no gap restored: the next section's own
	// header line takes over immediately.
	if idx > 0 {
		prev := &blocks[idx-1]
		prev.raw = trimTrailingBlankLines(prev.raw)
		if idx == len(blocks)-1 {
			prev.raw = append(prev.raw, "")
		}
	}
	out := make([]confBlock, 0, len(blocks)-1)
	out = append(out, blocks[:idx]...)
	out = append(out, blocks[idx+1:]...)
	return joinBlocks(out), true
}

// ---- [global] directive editing ----
//
// Settings > Service/Security/Logging edit specific [global] directives
// (workgroup, min protocol, interfaces, log level, ...) without ever
// regenerating the whole section the way renderShare regenerates a
// share -- an admin's own hand-added global directives (anything not in
// globalDirectiveKeys) survive byte for byte, exactly like every other
// block ApplyCreateShare/ApplyUpdateShare/ApplyDeleteShare leave alone.

// Directive is one "key = value" pair to set (or, with an empty Value,
// remove) inside [global]. Key is matched case-insensitively against
// smb.conf's own key casing.
type Directive struct {
	Key   string
	Value string
}

// GlobalDirectives returns every directive currently set in [global], for
// display -- an absent key simply isn't present in the map, exactly like
// SettingsRepo.All's own "caller supplies its own fallback" contract.
//
// Samba reads several [global] sections as one, and what stands above the
// first section as part of it.
func GlobalDirectives(content string) map[string]string {
	out := map[string]string{}
	for i, b := range splitBlocks(content) {
		if i == 0 || strings.EqualFold(b.name, "global") {
			maps.Copy(out, parseDirectives(b.raw))
		}
	}
	return out
}

// mayEndElsewhere: could the included file have a section of its own? Unknown
// is yes.
func mayEndElsewhere(value string) bool {
	value = strings.Trim(value, `"`)
	if !filepath.IsAbs(value) || strings.Contains(value, "%") {
		return true
	}
	data, err := os.ReadFile(value)
	if errors.Is(err, fs.ErrNotExist) {
		return false // Samba skips it
	}
	return err != nil || CountSections(string(data)) > 0 || namesOtherSources(string(data))
}

// applyDirectiveLines rewrites the lines in raw naming a key present in
// sets, in place, preserving every other line -- comments, blank lines,
// and any directive not mentioned in sets -- byte for byte. order fixes
// the sequence newly-appended directives (ones with no existing line to
// rewrite) are written in, so the same call always produces the same
// bytes rather than depending on Go's randomized map iteration.
func applyDirectiveLines(raw []string, sets map[string]string, order []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(raw)+len(sets))
	last := 0 // where a new line goes: right after the last setting
	included := false
	for _, st := range parseStatements(raw) {
		// The included file may end inside a section of its own. What follows
		// the include then belongs to that one.
		if included {
			out = append(out, st.lines...)
			continue
		}
		if st.key == "include" {
			included = mayEndElsewhere(st.value)
			out = append(out, st.lines...)
			continue
		}
		newVal, managed := sets[st.key]
		if st.key == "" || !managed {
			out = append(out, st.lines...)
			if st.key != "" || len(out) == 1 {
				last = len(out)
			}
			continue
		}
		if newVal == "" || seen[st.key] {
			continue // dropped entirely -- Samba's own default, or a duplicate
		}
		seen[st.key] = true
		if newVal == st.plain() {
			out = append(out, st.lines...)
		} else {
			out = append(out, directiveLine(st.key, newVal))
		}
		last = len(out)
	}
	var added []string
	for _, key := range order {
		if !seen[key] && sets[key] != "" {
			added = append(added, directiveLine(key, sets[key]))
		}
	}
	return append(out[:last:last], append(added, out[last:]...)...)
}

// emptyValue makes applyDirectiveLines write "key =", which overrides a value
// taken over from elsewhere.
const emptyValue = "\x00"

func directiveLine(key, value string) string {
	if value == emptyValue {
		return "   " + key + " ="
	}
	return "   " + key + " = " + value
}

// ApplySetGlobalDirectives updates or removes the directives in
// directives within [global], creating the section (prepended, per
// smb.conf(5)) if the file somehow has none yet -- real deployments
// always already have one, this only matters for a from-scratch file.
func ApplySetGlobalDirectives(content string, directives []Directive) string {
	sets := make(map[string]string, len(directives))
	order := make([]string, 0, len(directives))
	for _, d := range directives {
		key, _ := canonicalKey(d.Key)
		if _, exists := sets[key]; !exists {
			order = append(order, key)
		}
		sets[key] = d.Value
	}

	blocks := splitBlocks(content)
	last := -1
	for i, b := range blocks {
		if strings.EqualFold(b.name, "global") {
			last = i
		}
	}
	if last > 0 {
		none := map[string]string{}
		for key := range sets {
			none[key] = ""
		}
		for i, b := range blocks[:last] {
			if i == 0 || strings.EqualFold(b.name, "global") {
				blocks[i].raw = applyDirectiveLines(b.raw, none, nil)
			}
		}
		blocks[last].raw = applyDirectiveLines(blocks[last].raw, sets, order)
		return joinBlocks(blocks)
	}

	raw := []string{"[global]"}
	for _, key := range order {
		if sets[key] != "" {
			raw = append(raw, "   "+key+" = "+sets[key])
		}
	}
	blocks = append([]confBlock{blocks[0], {name: "global", raw: raw}}, blocks[1:]...)
	return joinBlocks(blocks)
}

// cleanUnixPath normalizes a Unix-style absolute path using "/" as the
// separator unconditionally -- a share's path names a location on the
// Samba host, which in production is always Linux regardless of what
// OS Sambly itself happens to be built or tested on, so this must never
// use path/filepath (OS-native-separator-aware, e.g. "\" on a Windows
// dev build) for this specific logic.
func cleanUnixPath(p string) string {
	if !strings.HasPrefix(p, "/") {
		return ""
	}
	var out []string
	for _, part := range strings.Split(p, "/") {
		switch part {
		case "", ".":
			continue
		case "..":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
		default:
			out = append(out, part)
		}
	}
	return "/" + strings.Join(out, "/")
}

// PathAllowed reports whether p resolves (after cleaning "." / ".."
// segments) to one of allowedDirs or a subdirectory of one -- the
// server-side enforcement of the same rule the design's wizard checks
// client-side (config.Filesystem.AllowedDirs, "the file browser and
// share wizard may never resolve a path outside these roots").
func PathAllowed(p string, allowedDirs []string) bool {
	clean := cleanUnixPath(p)
	if clean == "" {
		return false
	}
	for _, root := range allowedDirs {
		rc := cleanUnixPath(root)
		if rc != "" && beneathDir(clean, rc) {
			return true
		}
	}
	return false
}

// beneathDir reports whether p is dir or lies in it. Both are clean.
func beneathDir(p, dir string) bool {
	return p == dir || dir == "/" || strings.HasPrefix(p, dir+"/")
}

// ---- reading/writing the real file ----

// Every backup WriteShareConfig writes is named
// "<configPath>.sambly-<UTC HHMMSSmmm>.bak" -- a single joined digit
// string, syslog-style, down to the millisecond: two config writes
// landing in the same second are still each other's own file. The date
// is deliberately left out of the name itself -- it's already shown
// separately (formatted per the admin's own date/time setting) wherever
// the name is listed, and that display only goes down to the minute, so
// the name's own HHMMSSmmm is strictly finer-grained, not redundant. The
// marker distinguishes Sambly's own snapshots from anything else that
// might live next to smb.conf. confBackupKeep caps how many are kept;
// the oldest is deleted the moment a new one is written, so backups
// never accumulate forever. Every share create/update/enable/disable
// writes one, so the cap has to be well above a handful: at 3, a few
// quick clicks were enough to push out the last known-good config.
const (
	backupMarker     = ".sambly-"
	backupSuffix     = ".bak"
	backupTimeLayout = "150405" // HHMMSS; milliseconds appended separately

	// DefaultConfBackups is how many backups are kept until the admin
	// picks another number in Settings (conf_backup_keep).
	DefaultConfBackups = 20
)

// confBackupKeep is the live cap. Zero means "never set": the default.
var confBackupKeep atomic.Int64

// SetConfBackupKeep changes how many backups are kept from now on.
// Nothing is deleted here: a lower number takes effect when the next
// backup is written, so a wrong pick can still be put back.
func SetConfBackupKeep(n int) {
	if n > 0 {
		confBackupKeep.Store(int64(n))
	}
}

func confBackupLimit() int {
	if n := confBackupKeep.Load(); n > 0 {
		return int(n)
	}
	return DefaultConfBackups
}

// BackupGlobPattern returns the glob pattern matching every backup
// WriteShareConfig has ever written next to configPath.
func BackupGlobPattern(configPath string) string {
	return configPath + backupMarker + "*" + backupSuffix
}

func newBackupPath(configPath string) string {
	now := time.Now().UTC()
	stamp := now.Format(backupTimeLayout) + fmt.Sprintf("%03d", now.Nanosecond()/1e6)
	return configPath + backupMarker + stamp + backupSuffix
}

// pruneConfBackups keeps at most confBackupLimit of Sambly's own backups
// next to configPath, deleting the oldest first. Ordering is by each
// file's real mtime, not its name -- the name no longer carries a date
// (see the comment above newBackupPath), so a lexical sort would get the
// order wrong across a midnight boundary. Best-effort: a failure here
// must never fail or roll back the config write it rides along with.
func pruneConfBackups(configPath string) {
	keep := confBackupLimit()
	matches, err := filepath.Glob(BackupGlobPattern(configPath))
	if err != nil || len(matches) <= keep {
		return
	}
	sort.Slice(matches, func(i, j int) bool {
		ti, erri := os.Stat(matches[i])
		tj, errj := os.Stat(matches[j])
		if erri != nil || errj != nil {
			return matches[i] < matches[j] // shouldn't happen; keep a stable order
		}
		return ti.ModTime().Before(tj.ModTime())
	})
	for _, old := range matches[:len(matches)-keep] {
		os.Remove(old)
	}
}

// CreateBackupNow snapshots configPath immediately, independent of any
// write -- Settings > Logging's "Back up configuration now" button, for
// an admin who wants a checkpoint before making changes by hand outside
// Sambly. Returns the new backup file's base name. Subject to the same
// confBackupLimit cap as every backup WriteShareConfig writes -- this can
// prune one of those away, and vice versa; they share one rotation.
func CreateBackupNow(configPath string) (string, error) {
	perm := os.FileMode(0644)
	if info, err := os.Stat(configPath); err == nil {
		perm = info.Mode().Perm()
	}
	backupPath := newBackupPath(configPath)
	if err := copyFile(configPath, backupPath, perm); err != nil {
		return "", fmt.Errorf("samba: backing up config: %w", err)
	}
	pruneConfBackups(configPath)
	return filepath.Base(backupPath), nil
}

// ReadShareConfig returns the text of smb.conf. A file that isn't there reads
// as empty, as smbd's own directory exists: the first change creates it.
func ReadShareConfig(configPath string) (string, error) {
	data, err := os.ReadFile(configPath)
	if _, linkErr := os.Lstat(configPath); errors.Is(err, fs.ErrNotExist) && linkErr != nil {
		if info, dirErr := os.Stat(filepath.Dir(configPath)); configPath == defaultConfigPath || dirErr == nil && info.IsDir() {
			return "", nil
		}
	}
	if err != nil {
		return "", fmt.Errorf("samba: reading %s: %w", configPath, err)
	}
	return string(data), nil
}

// copyFile writes a whole copy or none: half a backup is worse than no backup.
func copyFile(src, dst string, perm os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), tempConfPrefix+"*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), perm)
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

const tempConfPrefix = ".sambly-smbconf-"

// RemoveTempConfs removes what a Sambly that was cut off left next to
// smb.conf. Called at start, before anything is written.
func RemoveTempConfs(configPath string) {
	dirs := map[string]bool{filepath.Dir(configPath): true}
	if real, err := filepath.EvalSymlinks(configPath); err == nil {
		dirs[filepath.Dir(real)] = true
	}
	for dir := range dirs {
		names, _ := filepath.Glob(filepath.Join(dir, tempConfPrefix+"*"))
		for _, n := range names {
			os.Remove(n)
		}
	}
}

// originalSuffix names the copy of the smb.conf from before Sambly's first
// change. Unlike the numbered backups it is never replaced or removed.
const originalSuffix = ".before-sambly"

func keepOriginal(configPath string, perm os.FileMode) error {
	original := configPath + originalSuffix
	if _, err := os.Lstat(original); err == nil {
		return nil
	}
	content, err := os.ReadFile(configPath)
	if err != nil || strings.Contains(string(content), strings.TrimSpace(confHeader)) {
		return err
	}
	return copyFile(configPath, original, perm)
}

// WriteShareConfig commits newContent to configPath the same way the
// design's wizard Review step promises: validate with `testparm -s`
// first, and only if that passes, back up the current file and replace
// it, then reload smbd. The config on disk is left completely untouched
// if testparm rejects the proposed content -- the returned
// TestparmResult carries the errors/warnings either way so the caller
// can surface them: an invalid configuration is never
// applied.
//
// Every write -- shares, settings, the raw editor, a restored backup --
// goes through here, which is why the banner is enforced here and nowhere
// else (see ApplySignature).
func WriteShareConfig(ctx context.Context, configPath, newContent string) (*TestparmResult, error) {
	newContent = ApplySignature(newContent)
	// Replace the file itself, not a link to it. Backups stay next to the
	// path Sambly was given, where they are looked for.
	target := configPath
	if real, err := filepath.EvalSymlinks(configPath); err == nil {
		target = real
	} else if _, linkErr := os.Lstat(configPath); linkErr == nil {
		// A link whose target is away, say on a disk that isn't mounted.
		return nil, fmt.Errorf("samba: following %s: %w", configPath, err)
	}
	dir := filepath.Dir(target)
	if target == defaultConfigPath {
		os.Mkdir(dir, 0o755) // elsewhere a missing directory may be a disk that is away
	}
	perm := os.FileMode(0644)
	info, statErr := os.Stat(target)
	if statErr == nil {
		perm = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, tempConfPrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("samba: creating temp config: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // no-op once the rename below succeeds

	if _, err := tmp.WriteString(newContent); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("samba: writing temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("samba: writing temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("samba: closing temp config: %w", err)
	}
	if statErr == nil {
		keepOwner(tmpPath, info)
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return nil, fmt.Errorf("samba: setting temp config permissions: %w", err)
	}

	// From here on a client that goes away must not leave the job half
	// done (a new file smbd was never told about).
	ctx = context.WithoutCancel(ctx)
	result, err := Testparm(ctx, tmpPath)
	if err != nil {
		return nil, err
	}
	if !result.OK {
		return result, nil // rejected -- configPath is never touched
	}

	backupPath := ""
	if statErr == nil {
		if err := keepOriginal(configPath, perm); err != nil {
			return result, fmt.Errorf("samba: keeping the original config: %w", err)
		}
		backupPath = newBackupPath(configPath)
		if err := copyFile(configPath, backupPath, perm); err != nil {
			return result, fmt.Errorf("samba: backing up config: %w", err)
		}
	}
	if err := os.Rename(tmpPath, target); err != nil {
		if backupPath != "" {
			os.Remove(backupPath)
		}
		return result, fmt.Errorf("samba: replacing config: %w", err)
	}
	pruneConfBackups(configPath)
	// The change is in place and will be used the next time smbd starts, so
	// this isn't a failure of the write.
	pid := smbdPID(ctx)
	if err := Control(ctx, Smbd, Reload); err != nil {
		result.ReloadError = err.Error()
	} else if pid > 0 {
		// Samba 4.19 crashes on some section names when it reads them again.
		time.Sleep(200 * time.Millisecond)
		if syscall.Kill(pid, 0) != nil && smbdPID(ctx) == 0 {
			result.ReloadError = "smbd stopped when it read the new smb.conf"
		}
	}
	return result, nil
}
