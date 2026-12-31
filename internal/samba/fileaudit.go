package samba

import (
	"context"
	"encoding/json"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// FullAuditSuccessOps is the `full_audit:success` operation list Sambly
// writes whenever an admin turns audit logging on (per-share or, via
// `[global]`, server-wide). vfs_full_audit's own recognized operation
// names are an exact-match, version-specific list (`man vfs_full_audit`)
// -- an unrecognized name makes the whole module fail to load and
// Samba refuses every connection to the share, not just the audit
// feature. All four names here are in every Samba from 4.13 to 4.23.
//
// "write" is a valid name too, but smbd never calls it: a client's writes
// go through "pwrite_send". "rmdir" is part of "unlinkat".
const FullAuditSuccessOps = "mkdirat renameat unlinkat pwrite_send"

// legacyFullAuditOps is what Sambly wrote before: it loads, but records no
// writes. SyncFileAudit replaces it.
const legacyFullAuditOps = "mkdirat renameat unlinkat write"

const fullAuditModule = "full_audit"

func vfsModules(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' || r == '\t' })
}

func hasModule(modules []string, name string) bool {
	for _, m := range modules {
		if strings.EqualFold(m, name) {
			return true
		}
	}
	return false
}

func withoutModule(modules []string, name string) []string {
	var out []string
	for _, m := range modules {
		if !strings.EqualFold(m, name) {
			out = append(out, m)
		}
	}
	return out
}

// FileAuditAll reports whether [global] turns file auditing on for every
// share.
func FileAuditAll(content string) bool {
	return hasModule(vfsModules(GlobalDirectives(content)["vfs objects"]), fullAuditModule)
}

// SetFileAuditAll returns the [global] directives that turn file auditing on
// or off for every share. Other modules on the list are not ours.
func SetFileAuditAll(current map[string]string, on bool) []Directive {
	modules, success := withoutModule(vfsModules(current["vfs objects"]), fullAuditModule), ""
	if on {
		modules, success = append(modules, fullAuditModule), FullAuditSuccessOps
	}
	return []Directive{
		{Key: "vfs objects", Value: strings.Join(modules, " ")},
		{Key: "full_audit:success", Value: success},
	}
}

func ownsFileAudit(d map[string]string) bool {
	for k := range d {
		if strings.HasPrefix(k, fullAuditModule+":") {
			return true
		}
	}
	return false
}

// SyncFileAudit makes the shares follow [global]'s file auditing. A share
// with its own "vfs objects" line (a recycle bin is enough) doesn't inherit
// the global one, so the module has to be on its line too; which operations
// are recorded still comes from [global]. That also tells the two apart: a
// share audited for itself has its own "full_audit:" lines, and is left
// alone when the server-wide setting goes off again. before is the file as
// it was, content the new one.
func SyncFileAudit(before, content string) string {
	was, on := FileAuditAll(before), FileAuditAll(content)
	blocks := splitBlocks(content)
	for i, b := range blocks {
		if b.name == "" {
			continue
		}
		d := parseDirectives(b.raw)
		sets := map[string]string{}
		if d["full_audit:success"] == legacyFullAuditOps {
			sets["full_audit:success"] = FullAuditSuccessOps
		}
		if modules := vfsModules(d["vfs objects"]); len(modules) > 0 && !strings.EqualFold(b.name, "global") {
			has := hasModule(modules, fullAuditModule)
			switch {
			case on && !has:
				sets["vfs objects"] = strings.Join(append(modules, fullAuditModule), " ")
			case was && !on && has && !ownsFileAudit(d):
				sets["vfs objects"] = strings.Join(withoutModule(modules, fullAuditModule), " ")
			}
		}
		if len(sets) > 0 {
			blocks[i].raw = applyDirectiveLines(b.raw, sets, nil)
		}
	}
	return joinBlocks(blocks)
}

// ---- reading the records back ----

// FileOp is one recorded file operation, or a run of identical ones: a large
// file arrives in many writes.
type FileOp struct {
	Time  time.Time // of the last one
	User  string
	IP    string
	Op    string // "write" | "rename" | "delete" | "mkdir" | "other"
	Raw   string // the operation as vfs_full_audit names it
	Path  string
	To    string // rename target; for a delete, where the recycle bin put it
	Count int
}

// fileOpsRead is how many journal records one request looks at.
const fileOpsRead = 3000

// ReadFileOps returns the recorded file operations, newest first.
// vfs_full_audit can only write to syslog, so they are in the system
// journal, not in a file of Samba's.
func ReadFileOps(ctx context.Context) ([]FileOp, error) {
	args := []string{"-t", "smbd_audit", "-r", "-q", "--no-pager",
		"-o", "json", "--output-fields=MESSAGE", "-n", strconv.Itoa(fileOpsRead)}
	// Any local account can log under this name; the journal itself records
	// which program did. After an upgrade a running smbd is "(deleted)".
	if smbd, err := exec.LookPath("smbd"); err == nil {
		if real, err := filepath.EvalSymlinks(smbd); err == nil {
			args = append(args, "_EXE="+real, "_EXE="+real+" (deleted)")
		}
	}
	out, errOut, code, err := runSplit(ctx, defaultTimeout, "journalctl", args...)
	if err != nil {
		return nil, err
	}
	if code != 0 && strings.TrimSpace(errOut) != "" {
		return nil, &CommandError{Output: strings.TrimSpace(errOut)}
	}
	return parseFileOps(out), nil
}

func parseFileOps(out string) []FileOp {
	var ops []FileOp
	for _, line := range strings.Split(out, "\n") {
		var rec struct {
			Message json.RawMessage `json:"MESSAGE"`
			Micros  string          `json:"__REALTIME_TIMESTAMP"`
		}
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue // blank, or cut off at the output limit
		}
		op, ok := parseFileOp(journalText(rec.Message))
		if !ok {
			continue // PAM logs its session lines under the same name
		}
		if us, err := strconv.ParseInt(rec.Micros, 10, 64); err == nil {
			op.Time = time.UnixMicro(us)
		}
		if n := len(ops); n > 0 {
			if p := &ops[n-1]; p.User == op.User && p.IP == op.IP && p.Raw == op.Raw && p.Path == op.Path && p.To == op.To {
				p.Count++
				continue
			}
		}
		ops = append(ops, op)
	}
	return ops
}

// journalText decodes a journal field: a string, or an array of byte values
// when it isn't plain UTF-8 text.
func journalText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var nums []int
	if json.Unmarshal(raw, &nums) != nil {
		return ""
	}
	b := make([]byte, len(nums))
	for i, n := range nums {
		b[i] = byte(n)
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

// renameSplit finds the "|" between the two paths of a rename. If there is
// more than one candidate, the paths usually share the directory they start
// in, so prefer the one where the second starts like the first.
func renameSplit(s string) int {
	first := -1
	for i := 0; i+1 < len(s); i++ {
		if s[i] != '|' || s[i+1] != '/' {
			continue
		}
		if first < 0 {
			first = i
		}
		if top := strings.IndexByte(s[1:], '/'); top > 0 && strings.HasPrefix(s[i+1:], s[:top+2]) {
			return i
		}
	}
	return first
}

// parseFileOp reads "user|address|operation|ok|path[|new path]", the format
// with vfs_full_audit's default prefix.
func parseFileOp(msg string) (FileOp, bool) {
	f := strings.SplitN(strings.TrimRight(msg, "\n"), "|", 5)
	if len(f) < 5 || f[3] != "ok" {
		return FileOp{}, false
	}
	op := FileOp{User: f[0], IP: f[1], Raw: f[2], Path: f[4], Op: "other", Count: 1}
	switch f[2] {
	case "pwrite_send", "pwrite":
		op.Op = "write"
	case "mkdirat":
		op.Op = "mkdir"
	case "unlinkat":
		op.Op = "delete"
	case "renameat":
		op.Op = "rename"
		// Both paths are absolute, and a name may contain "|".
		if i := renameSplit(op.Path); i >= 0 {
			op.Path, op.To = op.Path[:i], path.Clean(op.Path[i+1:]) // recycle writes "/./"
		}
		if strings.Contains(op.To, "/.recycle/") && !strings.Contains(op.Path, "/.recycle/") {
			op.Op = "delete"
		}
	}
	return op, true
}
