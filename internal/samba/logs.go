package samba

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// defaultLogFile is Samba's own compiled-in default on Debian/Ubuntu
// packaging -- used whenever
// smb.conf doesn't set `log file` explicitly, which Sambly itself never
// does (Settings > Logging only exposes log level and max log size, see
// internal/httpserver/global_config_handlers.go).
const defaultLogFile = "/var/log/samba/log.%m"

// maxLogReadBytes bounds how much of the log file gets read and parsed
// per request. It matches Samba's own default `max log size` (5000 KB,
// ~5MB) -- confirmed against a real production box's actual (unset,
// so default) max_log_size -- so a request never has more to chew
// through than roughly one rotation's worth of Samba's own logging.
const maxLogReadBytes = 5 * 1024 * 1024

// ResolveLogPath returns the configured log file of a daemon. Sambly never
// sets `log file` itself, but an admin could have. %m (Samba's per-machine
// macro) is the daemon's own name in the log it writes for itself.
func ResolveLogPath(name ServiceName, globalDirectives map[string]string) string {
	lf := strings.TrimSpace(globalDirectives["log file"])
	if lf == "" {
		lf = defaultLogFile
	}
	return strings.ReplaceAll(lf, "%m", string(name))
}

// LogEntry is one parsed smbd log record. Samba writes two lines per
// record -- a bracketed header (timestamp, numeric level, source
// file:line, function) and one or more indented message lines -- verified
// against a real production log.smbd, e.g.:
//
//	[2026/09/14 22:06:09.452030,  0] ../../source3/smbd/smb2_service.c:168(chdir_current_service)
//	  chdir_current_service: vfs_ChDir(/home/alice) failed: Permission denied. ...
type LogEntry struct {
	Time    time.Time
	TimeRaw string // preserved verbatim in case Time failed to parse
	Level   int
	Source  string // e.g. "smb2_service.c:168"
	Func    string // e.g. "chdir_current_service"
	Service string // module basename, e.g. "smb2_service" -- there is no real "service" field in Samba's log format, this substitutes the most useful thing actually available
	Message string
	Bucket  string // "error" | "warn" | "info" | "auth"
}

var logHeaderRe = regexp.MustCompile(`^\[(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2})\.\d+,\s*(\d+)\]\s+(\S+)\(([^)]*)\)\s*$`)

// authKeywords catches messages Samba doesn't tag with a distinct
// severity but that are clearly authentication-related -- smbd's numeric
// log level is a verbosity knob, not a category system, so this is a
// best-effort classification, not an exact one.
var authKeywords = []string{
	"auth", "password", "session_setup", "ntlm", "krb5",
	"logged in", "login", "checkpassword", "credential",
}

// startupBannerRe matches the banner every Samba daemon logs on a normal
// start ("smbd version 4.23.6-Ubuntu-... started."). Samba writes it at
// level 0 so it always reaches the log, which is not the same as it being
// an error.
var startupBannerRe = regexp.MustCompile(`^\s*(smbd|nmbd|winbindd|samba) version \S+ started\.`)

// notErrors are messages Samba logs at level 0, its most important one,
// although nothing is wrong: nmbd's list of workgroups, written on every
// reload, and what it says about interfaces it can't use (IPv6 only, or not
// up yet).
var notErrors = []struct{ text, bucket string }{
	{"dump_workgroups()", "info"},
	{"netbios name resolution is not supported for internet protocol version 6", "info"},
	{"has null ip address", "warn"},
	{"no local ipv4 non-loopback interfaces available, waiting", "warn"},
}

func classifyBucket(level int, funcName, message string) string {
	lower := strings.ToLower(funcName + " " + message)
	for _, kw := range authKeywords {
		if strings.Contains(lower, kw) {
			return "auth"
		}
	}
	for _, n := range notErrors {
		if level <= 0 && strings.Contains(lower, n.text) {
			return n.bucket
		}
	}
	switch {
	case startupBannerRe.MatchString(message):
		return "info"
	case level <= 0:
		return "error"
	case level == 1:
		return "warn"
	default:
		return "info"
	}
}

// serviceFromSource extracts a short module name from a source path like
// "../../source3/smbd/smb2_service.c:168".
func serviceFromSource(source string) string {
	base := source
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	if i := strings.IndexByte(base, ':'); i >= 0 {
		base = base[:i]
	}
	return strings.TrimSuffix(base, ".c")
}

// OpenLog opens a log file for reading. The path comes from smb.conf, so it
// may name anything: only a regular file is accepted, and opening never
// waits (a pipe would, until somebody writes to it).
func OpenLog(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("samba: %s is not a regular file", path)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// ReadLog reads and parses up to the last maxLogReadBytes of path,
// returning entries oldest-first plus the file's current size.
func ReadLog(path string) ([]LogEntry, int64, error) {
	f, info, err := OpenLog(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	size := info.Size()

	start := int64(0)
	if size > maxLogReadBytes {
		start = size - maxLogReadBytes
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return nil, 0, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLogReadBytes))
	if err != nil {
		return nil, 0, err
	}
	// If we seeked into the middle of the file, the first line is very
	// likely a fragment of a truncated record -- drop it rather than
	// risk mis-parsing it or misattributing its continuation lines.
	if start > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	return parseSmbdLog(data), size, nil
}

func parseSmbdLog(data []byte) []LogEntry {
	var entries []LogEntry
	var cur *LogEntry
	var msgLines []string

	flush := func() {
		if cur != nil {
			cur.Message = strings.Join(msgLines, "\n")
			cur.Bucket = classifyBucket(cur.Level, cur.Func, cur.Message)
			entries = append(entries, *cur)
		}
		cur = nil
		msgLines = nil
	}

	const maxLine = 64 * 1024 // one endless line must neither stop nor flood the viewer
	for len(data) > 0 {
		var raw []byte
		raw, data, _ = bytes.Cut(data, []byte("\n"))
		if len(raw) > maxLine {
			raw = append(raw[:maxLine:maxLine], "..."...)
		}
		line := strings.TrimSuffix(string(raw), "\r")
		if m := logHeaderRe.FindStringSubmatch(line); m != nil {
			flush()
			t, _ := time.ParseInLocation("2006/01/02 15:04:05", m[1], time.Local)
			lvl, _ := strconv.Atoi(m[2])
			cur = &LogEntry{
				Time:    t,
				TimeRaw: m[1],
				Level:   lvl,
				Source:  m[3],
				Func:    m[4],
				Service: serviceFromSource(m[3]),
			}
			continue
		}
		if cur != nil {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				msgLines = append(msgLines, trimmed)
			}
		}
		// Lines before any recognized header (e.g. a truncated first
		// record after seeking into the file) are dropped -- there is
		// nothing sensible to attach them to.
	}
	flush()
	return entries
}
