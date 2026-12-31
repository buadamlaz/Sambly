package samba

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// SessionInfo is one row of `smbstatus`'s first table: a connected
// client's SMB session (independent of which share(s) it has open --
// see ShareConnection for that).
type SessionInfo struct {
	ID         string // "" from the text output
	PID        string
	Username   string
	Group      string
	Machine    string // raw column text, e.g. "192.168.1.50 (ipv4:192.168.1.50:54321)"
	IP         string // best-effort extraction from Machine, "" if not found
	Protocol   string
	Encryption string
	Signing    string
}

// ShareConnection is one row of `smbstatus`'s second table: one PID's
// tree connection to one share. A single PID/session can appear more
// than once here if the client has more than one share open.
type ShareConnection struct {
	SessionID      string // SessionInfo.ID, "" from the text output
	Service        string
	PID            string
	Machine        string
	ConnectedAt    time.Time // zero if the timestamp didn't parse
	ConnectedAtRaw string    // always populated, verbatim from smbstatus
	Encryption     string
	Signing        string
}

// LockedFile is one row of `smbstatus`'s "Locked files" table -- one
// open file handle. Samba has no primitive to release a single handle
// without closing the whole share connection that opened it (see
// CloseShare), so this is read-only data.
type LockedFile struct {
	PID       string
	UID       string
	DenyMode  string
	Access    string
	RW        string
	Oplock    string
	SharePath string
	Name      string
	OpenedAt  time.Time
	OpenedRaw string
}

// SmbStatus is everything `smbstatus` reports in one run. Named to
// avoid colliding with this package's existing Status(ctx, name)
// function (a systemd unit's running/stopped state -- an unrelated
// concept despite the similar name).
type SmbStatus struct {
	Version     string
	Sessions    []SessionInfo
	Connections []ShareConnection
	Locks       []LockedFile
}

// GetSmbStatus runs `smbstatus` (no flags: version + all three tables)
// and parses its text output. Returns a zero SmbStatus, not an error,
// when smbd simply has nothing to report (an empty section is normal,
// not a failure) -- only a missing binary or a real exec failure is an
// error.
//
// Without the open files (GetLocks): sessions and connections come from the
// JSON output where Samba has it (4.17 and newer). The text has no safe
// borders between its columns, and one of them is a name the client chose.
func GetSmbStatus(ctx context.Context) (SmbStatus, error) {
	out, _, code, err := runSplit(ctx, defaultTimeout, "smbstatus", "--json")
	if err != nil {
		return SmbStatus{}, err
	}
	if code == 0 {
		if st, ok := parseSmbStatusJSON(out); ok {
			return st, nil
		}
	}
	return smbStatusText(ctx)
}

// GetLocks lists the open files.
func GetLocks(ctx context.Context) (SmbStatus, error) { return smbStatusText(ctx) }

func smbStatusText(ctx context.Context) (SmbStatus, error) {
	out, code, err := run(ctx, defaultTimeout, "smbstatus")
	if err != nil {
		return SmbStatus{}, err
	}
	// It also fails where smbd has never run: no table, but its version.
	if code != 0 && !strings.Contains(out, "Samba version") && !strings.Contains(out, "locking.tdb") {
		return SmbStatus{}, fmt.Errorf("samba: smbstatus exited %d: %s", code, strings.TrimSpace(out))
	}
	return ParseSmbStatus(out), nil
}

type smbCrypto struct{ Cipher, Degree string }

func (c smbCrypto) String() string {
	if c.Degree == "partial" && c.Cipher != "-" {
		return "partial(" + c.Cipher + ")"
	}
	return c.Cipher
}

func parseSmbStatusJSON(out string) (SmbStatus, bool) {
	type serverID struct{ PID string }
	var doc struct {
		Version  string
		Sessions map[string]struct {
			SessionID     string   `json:"session_id"`
			ServerID      serverID `json:"server_id"`
			Username      string
			Groupname     string
			RemoteMachine string `json:"remote_machine"`
			Hostname      string
			Dialect       string `json:"session_dialect"`
			Encryption    smbCrypto
			Signing       smbCrypto
		}
		Tcons map[string]struct {
			Service     string
			ServerID    serverID `json:"server_id"`
			SessionID   string   `json:"session_id"`
			Machine     string
			ConnectedAt string `json:"connected_at"`
			Encryption  smbCrypto
			Signing     smbCrypto
		}
	}
	i := strings.IndexByte(out, '{')
	if i < 0 || json.Unmarshal([]byte(out[i:]), &doc) != nil || doc.Version == "" {
		return SmbStatus{}, false
	}
	st := SmbStatus{Version: doc.Version}
	for _, id := range slices.Sorted(maps.Keys(doc.Sessions)) {
		s := doc.Sessions[id]
		machine := s.RemoteMachine + " (" + s.Hostname + ")"
		info := SessionInfo{ID: s.SessionID, PID: s.ServerID.PID, Username: s.Username, Group: s.Groupname, Machine: machine,
			Protocol: s.Dialect, Encryption: s.Encryption.String(), Signing: s.Signing.String()}
		if m := ipInParensRe.FindStringSubmatch("(" + s.Hostname + ")"); m != nil {
			info.IP = m[1]
		}
		st.Sessions = append(st.Sessions, info)
	}
	for _, id := range slices.Sorted(maps.Keys(doc.Tcons)) {
		c := doc.Tcons[id]
		at, _ := time.Parse(time.RFC3339Nano, c.ConnectedAt)
		st.Connections = append(st.Connections, ShareConnection{SessionID: c.SessionID, Service: c.Service, PID: c.ServerID.PID, Machine: c.Machine,
			ConnectedAtRaw: c.ConnectedAt, ConnectedAt: at, Encryption: c.Encryption.String(), Signing: c.Signing.String()})
	}
	return st, true
}

// CloseShare closes one PID's connection to one share via
// `smbcontrol <pid> close-share <service>`. This is the closest real
// primitive Samba offers to "disconnect this client" -- there is no
// message type that closes a single open file handle without taking
// down the whole share connection that holds it, so both the Sessions
// screen's per-row "Disconnect" and the Open Files screen's
// "Force-close handle" call this and say so plainly in their own
// confirmation copy.
func CloseShare(ctx context.Context, pid, service string) error {
	if !pidPattern.MatchString(pid) {
		return &InvalidInputError{Field: "pid"}
	}
	if service == "" || len(service) > 255 || strings.ContainsAny(service, "\r\n") {
		return &InvalidInputError{Field: "service"}
	}
	out, code, err := run(ctx, defaultTimeout, "smbcontrol", pid, "close-share", "--", service)
	if err != nil {
		return err
	}
	if code != 0 {
		return &CommandError{Output: strings.TrimSpace(out)}
	}
	return nil
}

// EndSession makes the smbd process serving one client exit, which closes
// everything that client has open. A client reconnects on its own and has
// to log in again -- unlike after CloseShare, where the session stays valid
// and the share can simply be opened again.
func EndSession(ctx context.Context, pid string) error {
	if !pidPattern.MatchString(pid) {
		return &InvalidInputError{Field: "pid"}
	}
	out, code, err := run(ctx, defaultTimeout, "smbcontrol", pid, "shutdown")
	if err != nil {
		return err
	}
	if code != 0 {
		return &CommandError{Output: strings.TrimSpace(out)}
	}
	return nil
}

// pidPattern rejects smbcontrol's own broadcast destinations ("smbd",
// "all", ...) here -- a PID for this call must be a specific process,
// never every smbd on the host.
var pidPattern = regexp.MustCompile(`^[0-9]{1,10}$`)

type InvalidInputError struct{ Field string }

func (e *InvalidInputError) Error() string { return "samba: invalid " + e.Field }

type CommandError struct{ Output string }

func (e *CommandError) Error() string { return "samba: command failed: " + e.Output }

var (
	sessionHeaderRe    = regexp.MustCompile(`(?i)^PID\s.*Username.*Machine`)
	connectionHeaderRe = regexp.MustCompile(`(?i)^Service\s.*pid.*Machine`)
	lockedFilesLineRe  = regexp.MustCompile(`(?i)^Locked files:`)
	lockedHeaderRe     = regexp.MustCompile(`(?i)^Pid\s`)
	dashLineRe         = regexp.MustCompile(`^-+$`)
	fieldSplitRe       = regexp.MustCompile(`\s{2,}`)
	versionLineRe      = regexp.MustCompile(`(?i)^Samba version (.+)$`)
	ipInParensRe       = regexp.MustCompile(`ipv[46]:([0-9a-fA-F.:]+):\d+`)
	// dateRe matches smbstatus's ctime-style timestamp column -- tolerant
	// of the exact tail shape, which is locale-dependent (confirmed
	// live: this codebase's own originally-assumed 24-hour/named-timezone
	// style, e.g. "Sat Sep 14 01:00:00 2026 CEST", is NOT what a real
	// Debian box necessarily produces -- one instead produced 12-hour
	// AM/PM with a bare 2-digit numeric offset, e.g. "Mon Sep 14 09:23:56
	// PM 2026 +03"). The optional trailing `\w+` group matches either
	// shape (a named zone is letters, a numeric offset's digits are also
	// \w) without needing to enumerate every possible zone format, and
	// naturally stops at the single space before the *next* column
	// starts, however many further columns follow -- the timestamp is
	// not necessarily the last one (Encryption/Signing follow it in the
	// Connections table).
	dateRe = regexp.MustCompile(`(?:Mon|Tue|Wed|Thu|Fri|Sat|Sun) (?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\s+\d{1,2} \d{1,2}:\d{2}:\d{2}(?: [AP]M)? \d{4}(?: [+-]?\w+)?`)
)

// ctimeLayouts are tried in order against smbstatus's trailing
// timestamp column; the first that parses wins. Go's reference time
// (Mon Jan 2 15:04:05 2006) covers 24-hour; "03:04:05 PM" covers
// 12-hour. "-07" is Go's layout token for a bare 2-digit-hour numeric
// UTC offset (no minutes, no colon) -- what "+03" needs. It must come
// before "MST", which also accepts "+03" but then treats it as an unknown
// zone name, i.e. as UTC.
var ctimeLayouts = []string{
	"Mon Jan 2 15:04:05 2006 -07",
	"Mon Jan 2 15:04:05 2006 -0700",
	"Mon Jan 2 15:04:05 2006 MST",
	"Mon Jan 2 15:04:05 2006",
	"Mon Jan 2 03:04:05 PM 2006 -07",
	"Mon Jan 2 03:04:05 PM 2006 -0700",
	"Mon Jan 2 03:04:05 PM 2006 MST",
	"Mon Jan 2 03:04:05 PM 2006",
}

type parseSection int

const (
	sectionNone parseSection = iota
	sectionSessions
	sectionConnections
	sectionLocksPending // "Locked files:" seen, waiting for its own header line
	sectionLocks
)

// ParseSmbStatus parses `smbstatus`'s plain-text output (no `--json` --
// that flag needs a newer Samba than this app assumes as a baseline).
// Column widths in this format aren't fixed, so fields are split on
// runs of 2+ spaces, which is how smbstatus pads every column to fit
// its widest value. This is best-effort against a format that has been
// stable across Samba releases but isn't a documented machine
// interface -- a row that doesn't split into the expected number of
// fields is skipped rather than guessed at.
func ParseSmbStatus(output string) SmbStatus {
	var st SmbStatus
	section := sectionNone
	pids := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(output))
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		if m := versionLineRe.FindStringSubmatch(trimmed); m != nil {
			st.Version = strings.TrimSpace(m[1])
			continue
		}
		if trimmed == "" {
			if section != sectionLocksPending {
				section = sectionNone
			}
			continue
		}
		if dashLineRe.MatchString(trimmed) {
			continue
		}
		if lockedFilesLineRe.MatchString(trimmed) {
			section = sectionLocksPending
			continue
		}
		if section == sectionLocksPending {
			if lockedHeaderRe.MatchString(trimmed) {
				section = sectionLocks
			}
			continue
		}
		if sessionHeaderRe.MatchString(trimmed) {
			section = sectionSessions
			continue
		}
		if connectionHeaderRe.MatchString(trimmed) {
			section = sectionConnections
			continue
		}

		switch section {
		case sectionSessions:
			if s, ok := parseSessionRow(trimmed); ok {
				st.Sessions = append(st.Sessions, s)
				pids[s.PID] = true
			} else {
				slog.Warn("smbstatus: a session that Sambly can't read", "line", trimmed)
			}
		case sectionConnections:
			if c, ok := parseConnectionRow(trimmed, pids); ok {
				st.Connections = append(st.Connections, c)
			} else {
				slog.Warn("smbstatus: a connection that Sambly can't read", "line", trimmed)
			}
		case sectionLocks:
			if l, ok := parseLockRow(trimmed); ok {
				st.Locks = append(st.Locks, l)
			}
		}
	}
	return st
}

// leadingPIDRe pulls a PID off the front of a row via its own regex
// rather than fieldSplitRe's normal 2+-space rule: confirmed live, a
// long real-world PID (e.g. a 7-digit "3298206") can be only a single
// space away from the next column, since smbstatus's column widths
// were evidently sized for shorter PIDs. Isolating the PID this way
// first means the rest of a row's columns can still be split on 2+
// spaces normally, regardless of how wide the PID itself is.
var leadingPIDRe = regexp.MustCompile(`^(\d+)\s+(.*)$`)

// The machine column is "name (ipv4:address:port)". A group may have blanks in
// its name when it comes from a domain.
var sessionRowRe = regexp.MustCompile(`^(\S+)\s+(\S.*?)\s+(\S+ \(ipv[46]:[^)]*\))\s+(\S+)\s+(\S+)\s+(\S.*)$`)

func parseSessionRow(line string) (SessionInfo, bool) {
	m := leadingPIDRe.FindStringSubmatch(line)
	if m == nil {
		return SessionInfo{}, false
	}
	pid, rest := m[1], m[2]
	f := fieldSplitRe.Split(rest, -1)
	// A text that fills its column is followed by one blank only: a name of
	// 12 characters, "partial(AES-128-GCM)".
	if m := sessionRowRe.FindStringSubmatch(rest); m != nil {
		f = m[1:]
	}
	if len(f) < 6 {
		return SessionInfo{}, false
	}
	machine := f[2]
	ip := ""
	if m := ipInParensRe.FindStringSubmatch(machine); m != nil {
		ip = m[1]
	}
	return SessionInfo{
		PID: pid, Username: f[0], Group: f[1], Machine: machine, IP: ip,
		Protocol: f[3], Encryption: f[4], Signing: f[5],
	}, true
}

// splitTrailingCtime cuts smbstatus's timestamp column (dateRe) out of
// line -- wherever it falls, not necessarily at the end -- and splices
// what's before and after it back together (joined by two spaces, so
// fieldSplitRe still sees a clean column boundary there regardless of
// how much whitespace the original line actually had) so the caller
// can split the remaining fixed columns normally.
func splitTrailingCtime(line string) (rest string, ts string, found bool) {
	loc := dateRe.FindStringIndex(line)
	if loc == nil {
		return line, "", false
	}
	rest = strings.TrimSpace(line[:loc[0]] + "  " + line[loc[1]:])
	ts = line[loc[0]:loc[1]]
	return rest, ts, true
}

func parseCtime(ts string) time.Time {
	// A single-digit day gets padded with an extra space by some ctime
	// variants ("Sep  4"); time.Parse's reference layout expects exactly
	// one space, so collapse repeats first.
	normalized := strings.Join(strings.Fields(ts), " ")
	for _, layout := range ctimeLayouts {
		if t, err := time.ParseInLocation(layout, normalized, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// parseConnectionRow reads "share pid machine <time> encryption signing". The
// share's name can have blanks in it, and so can the machine's, which the
// client chooses. pids are the processes of the sessions listed before; the
// first of them in the row is the connection's, whatever the client's name
// pretends.
func parseConnectionRow(line string, pids map[string]bool) (ShareConnection, bool) {
	loc := dateRe.FindStringIndex(line)
	if loc == nil {
		return ShareConnection{}, false
	}
	head := strings.TrimSpace(line[:loc[0]])
	for _, m := range numberRe.FindAllStringIndex(head, -1) {
		pid := strings.TrimSpace(head[m[0]:m[1]])
		if !pids[pid] {
			continue
		}
		ts := line[loc[0]:loc[1]]
		c := ShareConnection{Service: strings.TrimSpace(head[:m[0]]), PID: pid, Machine: strings.TrimSpace(head[m[1]:]),
			ConnectedAtRaw: ts, ConnectedAt: parseCtime(ts)}
		if f := strings.Fields(line[loc[1]:]); len(f) >= 2 {
			c.Encryption, c.Signing = f[0], strings.Join(f[1:], " ")
		}
		return c, c.Service != ""
	}
	return ShareConnection{}, false
}

var numberRe = regexp.MustCompile(`\s\d+\b`)

func parseLockRow(line string) (LockedFile, bool) {
	m := leadingPIDRe.FindStringSubmatch(line)
	if m == nil {
		return LockedFile{}, false
	}
	pid, rest := m[1], m[2]
	rest, ts, ok := splitTrailingCtime(rest)
	if !ok {
		return LockedFile{}, false
	}
	f := fieldSplitRe.Split(rest, -1)
	if len(f) < 7 {
		return LockedFile{}, false
	}
	// The name is the last column and may itself contain several spaces.
	name := f[6]
	if i := strings.LastIndex(rest, f[5]+"  "); i >= 0 && len(f) > 7 {
		if after := strings.TrimSpace(rest[i+len(f[5]):]); strings.HasPrefix(after, f[6]) {
			name = after
		}
	}
	return LockedFile{
		PID: pid, UID: f[0], DenyMode: f[1], Access: f[2], RW: f[3], Oplock: f[4],
		SharePath: f[5], Name: name, OpenedRaw: ts, OpenedAt: parseCtime(ts),
	}, true
}
