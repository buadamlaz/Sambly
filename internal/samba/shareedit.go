package samba

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Editing a share that may have been written by hand. Two rules: only the
// lines of settings that change are touched, and what a share takes over from
// elsewhere ([global], "copy =", a second section of the same name) counts as
// its value without being written into it.

// shareBlocks returns the indexes of every section called name. Samba reads
// several of them as one.
func shareBlocks(blocks []confBlock, name string) []int {
	var out []int
	if isReservedSection(name) {
		return nil
	}
	for i, b := range blocks {
		if b.name != "" && strings.EqualFold(b.name, name) {
			out = append(out, i)
		}
	}
	return out
}

// notInherited are settings [global] doesn't pass on, or that make no sense
// taken over.
var notInherited = map[string]bool{"path": true, "comment": true, "copy": true, "include": true}

// effectiveDirectives returns the settings of the share called name with
// those it takes over, and which keys the share sets itself.
func effectiveDirectives(blocks []confBlock, name string) (all map[string]string, own map[string]bool) {
	all, own = map[string]string{}, map[string]bool{}
	first := len(blocks)
	if idx := shareBlocks(blocks, name); len(idx) > 0 {
		first = idx[0]
	}
	for i, b := range blocks[:first] { // a [global] further down comes too late for it
		if i > 0 && !strings.EqualFold(b.name, "global") {
			continue // what stands above the first section counts as [global]
		}
		for k, v := range parseDirectives(b.raw) {
			if shareParams[k] && !notInherited[k] {
				all[k] = v
			}
		}
	}
	var add func(name string, depth int)
	add = func(name string, depth int) {
		for _, i := range shareBlocks(blocks, name) {
			for _, st := range parseStatements(blocks[i].raw) {
				switch {
				case st.key == "":
				case st.key == "copy" && depth < 5 && !strings.EqualFold(st.value, name):
					add(st.value, depth+1)
				default:
					all[st.key] = st.plain()
					if depth == 0 {
						own[st.key] = true
					}
				}
			}
		}
	}
	add(name, 0)
	return all, own
}

// plain is the value under the canonical name.
func (st confStatement) plain() string {
	if st.inverted {
		return yesNo(!DirectiveBool(st.value, false))
	}
	return st.value
}

// readShare returns the share called name as Samba sees it, as far as one
// file can tell.
func readShare(blocks []confBlock, name, guestAccount string, auditAll bool) (Share, bool) {
	idx := shareBlocks(blocks, name)
	if len(idx) == 0 {
		return Share{}, false
	}
	merged := confBlock{name: blocks[idx[0]].name}
	for _, i := range idx {
		merged.raw = append(merged.raw, blocks[i].raw...)
	}
	all, own := effectiveDirectives(blocks, name)
	sh := shareOf(merged, all, guestAccount, auditAll)
	sh.ownVFS = own["vfs objects"]
	if auditAll && sh.Audit {
		sh.Audit = slices.ContainsFunc(slices.Collect(maps.Keys(own)), func(k string) bool { return strings.HasPrefix(k, fullAuditModule+":") })
	}
	sh.Managed = strings.EqualFold(all["force group"], ForceGroupName(sh.Name))
	return sh, true
}

// absent is what a share without the line has. The other settings are off or
// empty then.
var absent = map[string]string{"guest ok": "no", "available": "yes"}

// ApplyUpdateShare changes the lines of an existing share that differ between
// the share as it is and sh, and nothing else. ok is false if there is no such
// share.
func ApplyUpdateShare(content string, sh Share) (string, bool) {
	changes, ok := ShareChanges(content, sh)
	if !ok {
		return content, false
	}
	return setShareLines(splitBlocks(content), sh.Name, changes), true
}

// ShareChanges lists the settings ApplyUpdateShare changes. An empty value
// means: as if there were no such line.
func ShareChanges(content string, sh Share) ([]Directive, bool) {
	guest := guestAccountOf(content)
	old, ok := readShare(splitBlocks(content), sh.Name, guest, FileAuditAll(content))
	if !ok {
		return nil, false
	}
	sh.GuestAccount, old.GuestAccount = guest, guest
	sh.OtherVFS, sh.Kept, sh.ownVFS = old.OtherVFS, old.Kept, old.ownVFS
	sh.Extra, old.Extra = nil, nil
	old.ByHand = !old.Managed
	if !old.ownVFS {
		sh.OtherVFS = GlobalVFS(content)
		old.OtherVFS = sh.OtherVFS
	}
	keepList(&sh.ValidUsers, old.ValidUsers)
	keepList(&sh.ReadUsers, old.ReadUsers)
	keepList(&sh.WriteUsers, old.WriteUsers)
	was, want := parseDirectives(renderShare(old)), parseDirectives(renderShare(sh))
	var changes []Directive
	for _, line := range renderShare(sh) {
		if key, _, ok := strings.Cut(line, "="); ok {
			if k, _ := canonicalKey(key); shareParams[k] && was[k] != want[k] {
				changes = append(changes, Directive{k, want[k]})
			}
		}
	}
	for k := range was {
		if _, still := want[k]; !still && shareParams[k] {
			changes = append(changes, Directive{k, ""})
		}
	}
	return changes, true
}

// keepList puts back the old order if the new list has the same members.
func keepList(list *[]string, old []string) {
	a, b := slices.Sorted(slices.Values(*list)), slices.Sorted(slices.Values(old))
	if slices.Equal(a, b) {
		*list = old
	}
}

// ApplySetShareEnabled turns a share on or off by its "available" line
// alone; every other line stays exactly as it is.
func ApplySetShareEnabled(content, name string, enabled bool) (string, bool) {
	blocks := splitBlocks(content)
	if len(shareBlocks(blocks, name)) == 0 {
		return content, false
	}
	value := ""
	if !enabled {
		value = "no"
	}
	return setShareLines(blocks, name, []Directive{{"available", value}}), true
}

// setShareLines sets or, for an empty value, removes settings of a share. A
// setting that would still come from elsewhere is written out instead.
func setShareLines(blocks []confBlock, name string, changes []Directive) string {
	idx := shareBlocks(blocks, name)
	last := idx[len(idx)-1] // of several sections the last one wins
	sets, none := map[string]string{}, map[string]string{}
	var order []string
	for _, c := range changes {
		sets[c.Key], none[c.Key] = c.Value, ""
		order = append(order, c.Key)
	}
	for _, i := range idx[:len(idx)-1] {
		blocks[i].raw = applyDirectiveLines(blocks[i].raw, none, nil)
	}
	original := blocks[last].raw
	blocks[last].raw = applyDirectiveLines(original, none, nil)
	inherited, _ := effectiveDirectives(blocks, name)
	blocks[last].raw = original
	auditAll := FileAuditAll(joinBlocks(blocks))
	for k, v := range sets {
		if k == "vfs objects" && v == "" {
			// Off are only Sambly's own modules; the others stay on.
			all := vfsModules(inherited[k])
			keep := withoutModule(all, "recycle")
			if !auditAll {
				keep = withoutModule(keep, fullAuditModule)
			}
			if len(keep) == len(all) {
				continue
			}
			if sets[k] = strings.Join(keep, " "); len(keep) == 0 {
				sets[k] = emptyValue
			}
			continue
		}
		if v == "" && inherited[k] != "" {
			if sets[k] = absent[k]; sets[k] == "" {
				sets[k] = emptyValue
			}
		}
	}
	slices.Sort(order)
	blocks[last].raw = applyDirectiveLines(original, sets, order)
	return joinBlocks(blocks)
}

// SyncShareAudit is SyncFileAudit for a share that was just written: with a
// "vfs objects" line of its own it doesn't get the server-wide file auditing
// from [global]. Other shares are left alone.
func SyncShareAudit(before, content, name string) string {
	old, _ := effectiveDirectives(splitBlocks(before), name)
	now, own := effectiveDirectives(splitBlocks(content), name)
	if !FileAuditAll(content) || !own["vfs objects"] || (old["path"] != "" && old["vfs objects"] == now["vfs objects"]) {
		return content
	}
	modules := vfsModules(now["vfs objects"])
	if len(modules) == 0 || hasModule(modules, fullAuditModule) {
		return content
	}
	return setShareLines(splitBlocks(content), name, []Directive{{"vfs objects", strings.Join(append(modules, fullAuditModule), " ")}})
}

// ShareAround is the share whose folder p lies in, or "".
func ShareAround(content, p, name string) string {
	for _, sh := range ListShares(content) {
		q := cleanUnixPath(sh.Path)
		if q != "" && q != cleanUnixPath(p) && !strings.EqualFold(sh.Name, name) && beneathDir(cleanUnixPath(p), q) {
			return sh.Name
		}
	}
	return ""
}

// OverlappingShares lists the shares other than name whose folder is p, lies in
// it or contains it.
func OverlappingShares(content, p, name string) []string {
	var out []string
	for _, sh := range ListShares(content) {
		if q := cleanUnixPath(sh.Path); q != "" && !strings.EqualFold(sh.Name, name) && (beneathDir(q, cleanUnixPath(p)) || beneathDir(cleanUnixPath(p), q)) {
			out = append(out, sh.Name)
		}
	}
	return out
}

// ---- does Samba understand it the same way? ----

// ShareChange says what a new smb.conf is meant to do.
type ShareChange struct {
	Name string // the one share it is about
	// Gone, Off, On: what must be true of it afterwards. None: it is there.
	Gone, Off, On bool
	// Set lists the settings that change (with Name "global": there).
	Set []Directive
}

// SideEffects asks testparm how Samba reads the new text and compares it with
// the file at configPath. others are the shares that would change without being
// meant to; noEffect says that the change itself would not arrive. That
// happens with include, copy and the registry, which one file can't tell.
// If the present file can't be read by Samba there is nothing to compare.
func SideEffects(ctx context.Context, configPath, newContent string, c ShareChange) (others []string, noEffect bool, result *TestparmResult, err error) {
	after, result, err := samplesOf(ctx, configPath, newContent)
	if err != nil || !result.OK {
		return nil, false, result, err
	}
	name := sectionKey(c.Name)
	global := name == "global"
	now, there := after[name]
	off := there && !DirectiveBool(valueOf(now, "available"), true)
	noEffect = there == c.Gone || (c.Off && !off) || (c.On && off) ||
		strings.EqualFold(GlobalDirectives(newContent)["config backend"], "registry") || !arrived(now, c.Set)

	out, _, code, err := runSplit(ctx, defaultTimeout, "testparm", "-s", configPath)
	if err != nil || code != 0 {
		return nil, noEffect, result, nil
	}
	before := testparmSections(out)
	for section, lines := range before {
		if section != name && !slices.Equal(lines, after[section]) && (!global || arrivedIn(lines, after[section], c.Set)) {
			others = append(others, section)
		}
	}
	for section := range after {
		if _, was := before[section]; !was && section != name {
			others = append(others, section)
		}
	}
	slices.Sort(others)
	return others, noEffect, result, nil
}

// checked are the settings whose value testparm prints the way it was written.
// The others are converted, or left out where they say the same as the default.
var checked = map[string]bool{"path": true, "comment": true, "valid users": true, "read list": true, "write list": true,
	"force group": true, "vfs objects": true, "hosts allow": true, "interfaces": true, "workgroup": true, "netbios name": true,
	"server string": true, "read only": true, "guest ok": true}

var removable = map[string]bool{"comment": true, "valid users": true, "read list": true, "write list": true, "force group": true}

// arrived: does the section have the values that were set? A line further
// down in an included file may say otherwise.
func arrived(now []string, set []Directive) bool {
	for _, d := range set {
		key, _ := canonicalKey(d.Key)
		got := valueOf(now, key)
		switch {
		case !checked[key]:
		case d.Value == "":
			// A line that was removed. Lists and texts have no default that
			// testparm would print.
			if got != "" && removable[key] {
				return false
			}
		case key == "read only" || key == "guest ok":
			// Not printed: as in [global], which may be either.
			if got != "" && DirectiveBool(got, false) != DirectiveBool(d.Value, false) {
				return false
			}
		case got == "": // the same as the default, or as in [global]
		case !strings.EqualFold(plainList(got), plainList(d.Value)):
			return false
		}
	}
	return true
}

func plainList(v string) string { return strings.Join(splitList(v), " ") }

// arrivedIn: does a setting meant for [global] show up in a share? A share's
// own lines may come and go for a good reason: testparm leaves out those that
// say the same as [global].
func arrivedIn(before, after []string, set []Directive) bool {
	for _, d := range set {
		key, _ := canonicalKey(d.Key)
		if v := valueOf(after, key); d.Value != "" && v != valueOf(before, key) && strings.Join(strings.Fields(v), " ") == strings.Join(strings.Fields(d.Value), " ") {
			return true
		}
	}
	return false
}

// samplesOf runs testparm on content as if it stood at configPath.
func samplesOf(ctx context.Context, configPath, content string) (map[string][]string, *TestparmResult, error) {
	dir := filepath.Dir(configPath)
	if real, err := filepath.EvalSymlinks(configPath); err == nil {
		dir = filepath.Dir(real)
	}
	if configPath == defaultConfigPath {
		os.Mkdir(dir, 0o755)
	}
	tmp, err := os.CreateTemp(dir, tempConfPrefix+"*")
	if err != nil {
		return nil, nil, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(content)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, nil, err
	}
	stdout, stderr, code, err := runSplit(ctx, defaultTimeout, "testparm", "-s", tmp.Name())
	if err != nil {
		return nil, nil, err
	}
	return testparmSections(stdout), classifyTestparm(stderr, code), nil
}

// testparmSections splits testparm's output into sorted lines per section.
func testparmSections(out string) map[string][]string {
	sections := map[string][]string{}
	for _, b := range splitBlocks(out) {
		if b.name == "" {
			continue
		}
		lines := []string{}
		for _, l := range b.raw[1:] {
			if l = strings.TrimSpace(l); l != "" && l[0] != '#' {
				lines = append(lines, l)
			}
		}
		slices.Sort(lines)
		sections[sectionKey(b.name)] = lines
	}
	return sections
}

// Samba drops doubled blanks in a section's name.
func sectionKey(name string) string { return strings.ToLower(strings.Join(strings.Fields(name), " ")) }

func valueOf(lines []string, key string) string {
	for _, l := range lines {
		if k, v, ok := strings.Cut(l, "="); ok {
			if c, _ := canonicalKey(k); c == key {
				return strings.TrimSpace(v)
			}
		}
	}
	return ""
}
