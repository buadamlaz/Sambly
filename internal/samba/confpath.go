package samba

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Which smb.conf? The one smbd uses, which an administrator may have moved
// with "-s" in the unit, a drop-in or /etc/default/samba. Following smbd
// means the file can also move later without Sambly editing the old one.

// ConfPath is the smb.conf in use.
type ConfPath struct {
	Path string // the file Sambly reads and writes
	// Start is what smbd was given. It differs from Path only when that file
	// hands over to another one with "config file".
	Start string
	// Moved: the other Samba programs would not find Path by themselves.
	Moved bool
	// Other is the file smbd uses when samba.config_path in Sambly's own
	// configuration names a different one.
	Other string
}

// How long an answer is good for: one page asks several times.
const confPathFor = 3 * time.Second

var confPath struct {
	sync.Mutex
	configured string
	found      ConfPath
	at         time.Time
}

// configuredPath is samba.config_path, for the programs run by runCmd.
var configuredPath string

// UseConfigPath tells the package which samba.config_path applies.
func UseConfigPath(configured string) { configuredPath = configured }

// FindConf returns the smb.conf in use. configured is samba.config_path: a
// path other than Samba's usual one is taken as it is.
func FindConf(ctx context.Context, configured string) ConfPath {
	confPath.Lock()
	defer confPath.Unlock()
	if confPath.configured == configured && time.Since(confPath.at) < confPathFor && !confPath.at.IsZero() {
		return confPath.found
	}
	usual := builtInConf(ctx)
	c := ConfPath{Start: smbdConf(ctx)}
	if c.Start == "" {
		c.Start = usual
	}
	if configured != "" && configured != defaultConfigPath && configured != c.Start {
		if used := followConfigFile(c.Start); !sameFile(used, configured) && !sameFile(c.Start, configured) {
			c.Other = used
		}
		c.Start = configured
	}
	c.Path = followConfigFile(c.Start)
	// The other programs don't follow "config file", only smbd does.
	c.Moved = c.Path != usual
	if ctx.Err() == nil {
		confPath.configured, confPath.found, confPath.at = configured, c, time.Now()
	}
	return c
}

func sameFile(a, b string) bool {
	if a == b {
		return true
	}
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)
	return errX == nil && errY == nil && os.SameFile(x, y)
}

// builtInConf is the path smbd was compiled with.
func builtInConf(ctx context.Context) string {
	if out, code, err := run(ctx, defaultTimeout, "smbd", "-b"); err == nil && code == 0 {
		if m := configFileRe.FindStringSubmatch(out); m != nil {
			return strings.TrimSpace(m[1])
		}
	}
	return defaultConfigPath
}

// smbdConf is the path given to smbd when it was started or, if it isn't
// running, the one it would be started with. "" if it gets none.
func smbdConf(ctx context.Context) string {
	if pid := smbdPID(ctx); pid > 0 {
		dir := filepath.Join("/proc", strconv.Itoa(pid))
		if raw, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil && len(raw) > 0 {
			env := map[string]string{}
			vars, _ := os.ReadFile(filepath.Join(dir, "environ"))
			for _, v := range strings.Split(string(vars), "\x00") {
				setVar(env, v)
			}
			cwd, _ := os.Readlink(filepath.Join(dir, "cwd"))
			return givenConf(strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00"), env, cwd)
		}
	}
	out, _, err := run(ctx, defaultTimeout, "systemctl", "cat", string(Smbd))
	if err != nil {
		return ""
	}
	return unitConf(out)
}

// smbdPID is the main process of the running smbd, or 0.
func smbdPID(ctx context.Context) int {
	if out, _, err := run(ctx, defaultTimeout, "systemctl", "show", string(Smbd), "-p", "MainPID", "--value"); err == nil {
		if pid, _ := strconv.Atoi(strings.TrimSpace(out)); pid > 0 {
			comm, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "comm"))
			if strings.TrimSpace(string(comm)) == "smbd" {
				return pid
			}
		}
	}
	return findSmbd("/proc") // started without systemd, or by a script
}

// givenConf is the smb.conf smbd takes from its arguments, else from its
// environment. cwd is where a relative path starts.
func givenConf(args []string, env map[string]string, cwd string) string {
	found := confArg(args)
	if found == "" {
		found = env["SMB_CONF_PATH"]
	}
	if found != "" && !filepath.IsAbs(found) && filepath.IsAbs(cwd) {
		found = filepath.Join(cwd, found)
		if _, err := os.Stat(found); err != nil {
			return "" // smbd has changed its directory since
		}
	}
	if !filepath.IsAbs(found) || strings.ContainsAny(found, "\n\r") {
		return ""
	}
	return filepath.Clean(found)
}

func printsOnly(args []string) bool {
	for _, a := range args[1:] {
		switch a {
		case "-b", "--build-options", "-V", "--version", "-?", "--help", "--usage":
			return true
		}
	}
	return false
}

// findSmbd returns the running smbd, or 0. Any local user can name a program
// "smbd", and a container's smbd shows up here too, so only root's own
// smbd from this system counts.
func findSmbd(proc string) int {
	program, err := exec.LookPath("smbd")
	if err != nil {
		return 0
	}
	if real, err := filepath.EvalSymlinks(program); err == nil {
		program = real
	}
	here, err := os.Readlink(filepath.Join(proc, "self/ns/pid"))
	if err != nil {
		return 0
	}
	entries, _ := os.ReadDir(proc)
	best := 0
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || (best != 0 && pid > best) {
			continue
		}
		dir := filepath.Join(proc, e.Name())
		comm, _ := os.ReadFile(filepath.Join(dir, "comm"))
		if strings.TrimSpace(string(comm)) != "smbd" {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != 0 {
			continue
		}
		exe, _ := os.Readlink(filepath.Join(dir, "exe"))
		ns, _ := os.Readlink(filepath.Join(dir, "ns/pid"))
		cmdline, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
		// One that only prints something is not the server; Sambly itself runs
		// those.
		if printsOnly(strings.Split(string(cmdline), "\x00")) {
			continue
		}
		// smbd's helpers rename themselves ("smbd: notifyd .").
		if strings.TrimSuffix(exe, " (deleted)") != program || ns != here || bytes.HasPrefix(cmdline, []byte("smbd: ")) {
			continue
		}
		best = pid
	}
	return best
}

var unitVarRe = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?`)

func setVar(vars map[string]string, assignment string) {
	if k, v, ok := strings.Cut(assignment, "="); ok {
		vars[strings.TrimSpace(k)] = v
	}
}

// The distribution's own place for smbd's options, read by its unit.
const defaultsFile = "/etc/default/samba"

// unitConf finds the smb.conf in the text of smbd's unit and its drop-ins, as
// "systemctl cat" prints them.
func unitConf(text string) string {
	vars := map[string]string{}
	exec, cwd := "", "/"
	var files []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\\\n", " "), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || strings.HasPrefix(key, "#") || strings.HasPrefix(key, ";") {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "ExecStart":
			exec = value // an empty one resets it, the next one counts
		case "WorkingDirectory":
			cwd = value
		case "Environment":
			if value == "" {
				clear(vars)
			}
			for _, a := range splitQuoted(value) {
				setVar(vars, a)
			}
		case "EnvironmentFile":
			if files = append(files, strings.TrimPrefix(value, "-")); value == "" {
				files = nil
			}
		}
	}
	for _, f := range files { // these win over Environment=
		readVars(vars, f)
	}
	if exec == "" && len(files) == 0 { // a masked unit shows nothing
		readVars(vars, defaultsFile)
		exec = "smbd $SMBDOPTIONS"
	}
	var args []string
	for _, word := range splitQuoted(exec) {
		// A variable that is a word of its own is split into words.
		if m := unitVarRe.FindStringSubmatch(word); m != nil && word == "$"+m[1] {
			args = append(args, splitQuoted(vars[m[1]])...)
			continue
		}
		args = append(args, unitVarRe.ReplaceAllStringFunc(word, func(v string) string { return vars[strings.Trim(v, "${}")] }))
	}
	return givenConf(args, vars, cwd)
}

// readVars reads a file of assignments. One pair of quotes around a value is
// removed, and in double quotes the backslash before a special character.
func readVars(vars map[string]string, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\\\n", ""), "\n") {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok || line[0] == '#' || line[0] == ';' {
			continue
		}
		v = strings.TrimSpace(v)
		if n := len(v); n > 1 && v[0] == v[n-1] && (v[0] == '"' || v[0] == '\'') {
			if v[0] == '"' {
				v = strings.NewReplacer(`\"`, `"`, `\\`, `\`, "\\$", "$", "\\`", "`").Replace(v[1 : n-1])
			} else {
				v = v[1 : n-1]
			}
		}
		vars[strings.TrimSpace(k)] = v
	}
}

// splitQuoted splits at blanks, except in quotes and after a backslash.
func splitQuoted(s string) []string {
	var out []string
	var cur strings.Builder
	quote, open, escaped := byte(0), false, false
	for i := range len(s) { // bytes: a path may not be UTF-8
		r := s[i]
		switch {
		case escaped:
			cur.WriteByte(r)
			escaped = false
		case r == '\\' && quote != '\'':
			escaped = true
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteByte(r)
		case r == '"' || r == '\'':
			quote, open = r, true
		case r == ' ' || r == '\t':
			if open || cur.Len() > 0 {
				out = append(out, cur.String())
			}
			cur.Reset()
			open = false
		default:
			cur.WriteByte(r)
		}
	}
	if open || cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// confArg finds -s/--configfile in smbd's arguments. args[0] is the program.
func confArg(args []string) string {
	found := ""
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--configfile" && i+1 < len(args):
			i++
			found = args[i]
		case strings.HasPrefix(a, "--configfile="):
			found = strings.TrimPrefix(a, "--configfile=")
		case strings.HasPrefix(a, "--") || !strings.HasPrefix(a, "-"):
		default:
			// Short options can be joined: -Ds /path, -Fs/path, -d3
			for j, c := range a[1:] {
				if !strings.ContainsRune("sdlpO", c) {
					continue // takes no value
				}
				value := strings.TrimPrefix(a[j+2:], "=")
				if value == "" && i+1 < len(args) {
					i++
					value = args[i]
				}
				if c == 's' {
					found = value
				}
				break
			}
		}
	}
	return found
}

// followConfigFile follows "config file = /other" in [global]: Samba then
// reads that file instead, if it exists.
func followConfigFile(path string) string {
	seen := []string{path}
	for len(seen) < 5 {
		next := configFileIn(path, 0)
		if !filepath.IsAbs(next) || strings.Contains(next, "%") || slices.Contains(seen, next) {
			break
		}
		if info, err := os.Stat(next); err != nil || !info.Mode().IsRegular() {
			break
		}
		path = next
		seen = append(seen, path)
	}
	return path
}

// configFileIn is the "config file" that the [global] of the file at path
// sets, itself or through an include.
func configFileIn(path string, depth int) string {
	content, err := os.ReadFile(path)
	if err != nil || depth > 5 {
		return ""
	}
	found, global := "", true
	for _, b := range splitBlocks(string(content)) {
		if b.name != "" {
			global = strings.EqualFold(b.name, "global")
		}
		if !global {
			continue
		}
		for _, st := range parseStatements(b.raw) {
			value := strings.Trim(st.value, `"`)
			switch st.key {
			case "config file":
				found = value
			case "include":
				if !strings.Contains(value, "%") {
					if !filepath.IsAbs(value) {
						value = filepath.Join(filepath.Dir(path), value)
					}
					if in := configFileIn(value, depth+1); in != "" {
						found = in
					}
				}
			}
		}
	}
	return found
}

// withConf adds the smb.conf in use to a program that would otherwise read
// the usual one: with another file come another user database and other
// places to find smbd in.
func withConf(ctx context.Context, name string, args []string) []string {
	option := ""
	switch name {
	case "pdbedit", "smbstatus", "smbcontrol":
		option = "-s"
	case "smbpasswd":
		option = "-c"
	}
	if option == "" || configuredPath == "" {
		return args
	}
	c := FindConf(ctx, configuredPath)
	if _, err := os.Stat(c.Path); !c.Moved || err != nil {
		return args
	}
	return append([]string{option, c.Path}, args...)
}

var elsewhereKeys = []string{"include", "config backend", "registry shares", "config file"}

// OtherShares lists the shares Samba has that are not in content, the text
// of the smb.conf at path: those of included files and of the registry.
func OtherShares(ctx context.Context, path, content string) []string {
	names := userShares(content)
	if !namesOtherSources(content) {
		return names
	}
	out, _, code, err := runSplit(ctx, defaultTimeout, "testparm", "-s", path)
	if err != nil || code != 0 {
		return names
	}
	for _, sh := range ListShares(out) {
		if _, here := FindShare(content, sh.Name); !here {
			names = append(names, sh.Name)
		}
	}
	return names
}

// userShares lists what users share themselves with "net usershare".
func userShares(content string) []string {
	dir := GlobalDirectives(content)["usershare path"]
	if dir == "" {
		dir = "/var/lib/samba/usershares"
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if _, here := FindShare(content, e.Name()); !here && e.Type().IsRegular() && ValidShareName(e.Name()) && len(names) < 200 {
			names = append(names, e.Name())
		}
	}
	return names
}

func namesOtherSources(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		key, _, ok := strings.Cut(line, "=")
		if k, _ := canonicalKey(key); ok && slices.Contains(elsewhereKeys, k) {
			return true
		}
	}
	return false
}

// Existing describes the Samba already on this machine, for the installer.
type Existing struct {
	Conf   ConfPath
	Exists bool // the file is there
	Shares int
	Runs   bool     // smbd is running, however it was started
	DC     bool     // an Active Directory domain controller
	Errors []string // why testparm refuses the file
}

func LookAround(ctx context.Context, configured string) Existing {
	e := Existing{Conf: FindConf(ctx, configured), Runs: smbdPID(ctx) > 0}
	content, err := os.ReadFile(e.Conf.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return e
	}
	e.Exists = true
	e.Shares = len(ListShares(string(content))) + len(OtherShares(ctx, e.Conf.Path, string(content)))
	if result, err := Testparm(ctx, e.Conf.Path); err == nil && !result.OK {
		// The value it dislikes is often only named in a warning.
		e.Errors = append(result.Warnings, result.Errors...)
	}
	role, _, _, _ := runSplit(ctx, defaultTimeout, "testparm", "-s", "--parameter-name=server role", e.Conf.Path)
	e.DC = strings.Contains(strings.ReplaceAll(strings.ToLower(role), "_", " "), "active directory d")
	return e
}
