package samba

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// edit changes one share the way the API does and returns which lines are new
// and which are gone.
func edit(t *testing.T, src, name string, change func(*Share)) (added, removed []string, out string) {
	t.Helper()
	sh, ok := FindShare(src, name)
	if !ok {
		t.Fatalf("no share %s", name)
	}
	sh.ByHand = !sh.Managed
	change(&sh)
	out, ok = ApplyUpdateShare(src, sh)
	if !ok {
		t.Fatal("not updated")
	}
	a, b := strings.Split(src, "\n"), strings.Split(out, "\n")
	for _, l := range b {
		if !slices.Contains(a, l) {
			added = append(added, strings.TrimSpace(l))
		}
	}
	for _, l := range a {
		if !slices.Contains(b, l) {
			removed = append(removed, strings.TrimSpace(l))
		}
	}
	return
}

func want(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

func comment(sh *Share) { sh.Comment = "yeni" }

func TestEditOfAShareWrittenByHand(t *testing.T) {
	for name, block := range map[string]string{
		"own group":      "   force group = staff2\n   veto files = /*.exe/\n   vfs objects = recycle fruit\n   create mask = 0664\n",
		"nothing set":    "",
		"latin-5 path":   "   comment = M\xfc\xfeteri\n",
		"note at a line": "   ; keep me\n   writeable=YES\n",
	} {
		src := "[global]\n   workgroup = W\n\n[a]\n   path = /srv/M\xfc\xfeteri\n" + block + "\n[b]\n   path = /b\n"
		added, removed, _ := edit(t, src, "a", comment)
		want(t, name+": added", added, "comment = yeni")
		if len(removed) > 0 && !strings.HasPrefix(removed[0], "comment") {
			t.Errorf("%s: removed %q", name, removed)
		}
	}
}

func TestInheritedSettings(t *testing.T) {
	src := "[global]\n   read only = no\n   guest ok = yes\n\n[sablon]\n   path = /s\n   available = no\n   valid users = ali\n\n[a]\n   copy = sablon\n   path = /a\n"
	sh, _ := FindShare(src, "a")
	if sh.ReadOnly || !sh.Guest || sh.Enabled || !slices.Equal(sh.ValidUsers, []string{"ali"}) || sh.Path != "/a" {
		t.Errorf("%+v", sh)
	}
	added, _, _ := edit(t, src, "a", comment)
	want(t, "comment", added, "comment = yeni")
	added, _, _ = edit(t, src, "a", func(sh *Share) { sh.Guest = false })
	want(t, "guest off", added, "guest ok = no")
	added, _, _ = edit(t, src, "a", func(sh *Share) { sh.ValidUsers = nil })
	want(t, "users off", added, "valid users =")
	on, _ := ApplySetShareEnabled(src, "a", true)
	if sh, _ := FindShare(on, "a"); !sh.Enabled {
		t.Errorf("still off:\n%s", on)
	}
}

func TestIncludeAfterAShare(t *testing.T) {
	src := "[global]\n   workgroup = W\n   include = /etc/samba/g.conf\n\n[a]\n   path = /a\n   include = /etc/samba/b.conf\n"
	off, _ := ApplySetShareEnabled(src, "a", false)
	if !strings.Contains(off, "path = /a\n   available = no\n   include") {
		t.Errorf("written after the include:\n%s", off)
	}
	g := ApplySetGlobalDirectives(src, []Directive{{"hosts allow", "10."}})
	if !strings.Contains(g, "workgroup = W\n   hosts allow = 10.\n   include") {
		t.Errorf("written after the include:\n%s", g)
	}
}

func TestSeveralSectionsOfOneName(t *testing.T) {
	src := "[a]\n   path = /a\n   available = no\n\n[b]\n   path = /b\n\n[A]\n   available = yes\n   read only = no\n"
	if n := len(ListShares(src)); n != 2 {
		t.Errorf("%d shares", n)
	}
	sh, _ := FindShare(src, "a")
	if !sh.Enabled || sh.ReadOnly || sh.Path != "/a" {
		t.Errorf("%+v", sh)
	}
	off, _ := ApplySetShareEnabled(src, "a", false)
	if sh, _ := FindShare(off, "a"); sh.Enabled {
		t.Errorf("still on:\n%s", off)
	}
	gone, _ := ApplyDeleteShare(src, "a")
	if _, there := FindShare(gone, "a"); there {
		t.Errorf("still there:\n%s", gone)
	}
}

func TestAuditOfOneShareLeavesTheOthersAlone(t *testing.T) {
	src := "[global]\n   vfs objects = full_audit\n\n[a]\n   path = /a\n   vfs objects = fruit\n"
	out := SyncShareAudit(src, ApplyCreateShare(src, Share{Name: "n", Path: "/n", Recycle: true}), "n")
	if !strings.Contains(out, "vfs objects = fruit\n") || !strings.Contains(out, "vfs objects = recycle full_audit") {
		t.Error(out)
	}
	sh, _ := FindShare(src, "a")
	sh.Comment = "x"
	edited, _ := ApplyUpdateShare(src, sh)
	if out := SyncShareAudit(src, edited, "a"); out != edited {
		t.Errorf("a comment changed the modules:\n%s", out)
	}
}

func TestOverlappingShares(t *testing.T) {
	src := "[a]\n path=/d/veri/ofis\n[b]\n path=/d/veri\n[c]\n path=/d/veriler\n"
	want(t, "nested", OverlappingShares(src, "/d/veri", "b"), "a")
	want(t, "inside another", OverlappingShares(src, "/d/veriler/alt", "x"), "c")
	want(t, "same folder", OverlappingShares(src, "/d/veri/", "x"), "a", "b")
}

func TestSideEffects(t *testing.T) {
	if _, err := exec.LookPath("testparm"); err != nil {
		t.Skip("no testparm")
	}
	dir := t.TempDir()
	conf := filepath.Join(dir, "smb.conf")
	inc := filepath.Join(dir, "inc.conf")
	os.WriteFile(inc, []byte("[b]\n path = /b\n"), 0644)
	src := "[global]\n   workgroup = W\n\n[a]\n   path = /a\n   include = " + inc + "\n"
	os.WriteFile(conf, []byte(src), 0644)
	for name, c := range map[string]struct {
		content  string
		change   ShareChange
		others   []string
		noEffect bool
	}{
		"good":          {strings.Replace(src, "/a\n", "/a\n   available = no\n", 1), ShareChange{Name: "a", Off: true}, nil, false},
		"wrong share":   {src + "   available = no\n", ShareChange{Name: "a", Off: true}, []string{"b"}, true},
		"new":           {src + "\n[c]\n   path = /c\n", ShareChange{Name: "C"}, nil, false},
		"registry":      {strings.Replace(src, "W\n", "W\n   config backend = registry\n", 1), ShareChange{Name: "a"}, []string{"b"}, true},
		"global strays": {src + "   hosts allow = 10.\n", ShareChange{Name: "global", Set: []Directive{{"hosts allow", "10."}}}, []string{"b"}, false},
		"not gone":      {src, ShareChange{Name: "b", Gone: true}, nil, true},
	} {
		others, noEffect, res, err := SideEffects(context.Background(), conf, c.content, c.change)
		if err != nil || !res.OK {
			t.Errorf("%s: %v %+v", name, err, res)
			continue
		}
		if noEffect != c.noEffect || (name != "registry" && !slices.Equal(others, c.others)) {
			t.Errorf("%s: others %q, noEffect %v", name, others, noEffect)
		}
	}
}

func TestDanglingLinkIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "smb.conf")
	os.Symlink(filepath.Join(dir, "away", "smb.conf"), conf)
	if _, err := ReadShareConfig(conf); err == nil {
		t.Error("read as empty")
	}
	if _, err := WriteShareConfig(context.Background(), conf, "[global]\n"); err == nil {
		t.Error("written")
	}
	if info, _ := os.Lstat(conf); info.Mode()&os.ModeSymlink == 0 {
		t.Error("the link is gone")
	}
}

func TestQuotedMembers(t *testing.T) {
	src := "[a]\n   path = /a\n   valid users = @\"proje ekibi\" veli, +x\n"
	sh, _ := FindShare(src, "a")
	want(t, "members", sh.ValidUsers, "@proje ekibi", "veli", "+x")
	added, _, _ := edit(t, src, "a", func(sh *Share) {
		sh.Comment = "yeni"
		sh.ValidUsers = []string{"veli", "+x", "@proje ekibi"} // the wizard's order
	})
	want(t, "comment", added, "comment = yeni")
	added, _, _ = edit(t, src, "a", func(sh *Share) { sh.ValidUsers = []string{"@proje ekibi"} })
	want(t, "one left", added, `valid users = "@proje ekibi"`)
}

func TestRecycleOnAndOffWithServerWideAudit(t *testing.T) {
	src := "[global]\n   vfs objects = full_audit\n\n[a]\n   path = /a\n"
	on := func(sh *Share) { sh.Recycle = true }
	_, _, with := edit(t, src, "a", on)
	with = SyncShareAudit(src, with, "a")
	if !strings.Contains(with, "vfs objects = recycle full_audit") {
		t.Errorf("on:\n%s", with)
	}
	_, _, off := edit(t, with, "a", func(sh *Share) { sh.Recycle = false })
	if strings.TrimSpace(off) != strings.TrimSpace(src) {
		t.Errorf("off is not the original:\n%s", off)
	}
}

func TestSeveralGlobalSections(t *testing.T) {
	src := "hosts allow = 1.\n[global]\n   hosts allow = 2.\n[a]\n   path = /a\n[global]\n   hosts allow = 3.\n   read only = no\n"
	if v := GlobalDirectives(src)["hosts allow"]; v != "3." {
		t.Error(v)
	}
	if v := GlobalDirectives(ApplySetGlobalDirectives(src, []Directive{{"hosts allow", ""}}))["hosts allow"]; v != "" {
		t.Error(v)
	}
	if sh, _ := FindShare(src, "a"); !sh.ReadOnly {
		t.Error("a [global] after the share doesn't apply to it")
	}
}

func TestChangeThatDoesNotArrive(t *testing.T) {
	if _, err := exec.LookPath("testparm"); err != nil {
		t.Skip("no testparm")
	}
	dir := t.TempDir()
	inc := filepath.Join(dir, "i.conf")
	os.WriteFile(inc, []byte("valid users = ali veli\n"), 0644)
	conf := filepath.Join(dir, "smb.conf")
	src := "[a  b]\n   path = /a\n   valid users = ali veli\n   include = " + inc + "\n"
	os.WriteFile(conf, []byte(src), 0644)
	sh, _ := FindShare(src, "a  b")
	sh.ByHand, sh.ValidUsers = true, []string{"ali"}
	changes, _ := ShareChanges(src, sh)
	out, _ := ApplyUpdateShare(src, sh)
	if _, noEffect, _, err := SideEffects(context.Background(), conf, out, ShareChange{Name: "a  b", Set: changes}); err != nil || !noEffect {
		t.Errorf("the include still lets veli in: %v %v", noEffect, err)
	}
	os.WriteFile(inc, nil, 0644)
	if others, noEffect, _, err := SideEffects(context.Background(), conf, out, ShareChange{Name: "a  b", Set: changes}); err != nil || noEffect || others != nil {
		t.Errorf("refused: %v %v %v", others, noEffect, err)
	}
}

func TestCopyFileIsWholeOrNothing(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a"), []byte("x"), 0600)
	os.Mkdir(filepath.Join(dir, "b"), 0755)
	if err := copyFile(filepath.Join(dir, "a"), filepath.Join(dir, "b"), 0600); err == nil {
		t.Error("replaced a directory")
	}
	RemoveTempConfs(filepath.Join(dir, "smb.conf"))
	if left, _ := filepath.Glob(filepath.Join(dir, tempConfPrefix+"*")); left != nil {
		t.Error(left)
	}
}

func TestLinesAfterAnInclude(t *testing.T) {
	dir := t.TempDir()
	plain, other := filepath.Join(dir, "plain.conf"), filepath.Join(dir, "other.conf")
	os.WriteFile(plain, []byte("read only = no\n"), 0644)
	os.WriteFile(other, []byte("[b]\n path = /b\n"), 0644)
	src := "[a]\n   path = /a\n   include = " + plain + "\n   write list = bob\n   valid users = bob ali\n"
	_, removed, _ := edit(t, src, "a", func(sh *Share) { sh.WriteUsers = nil })
	want(t, "no section in the file: the line goes", removed, "write list = bob")
	if _, err := exec.LookPath("testparm"); err != nil {
		t.Skip("no testparm")
	}
	conf := filepath.Join(dir, "smb.conf")
	src = strings.Replace(src, plain, "sub/%m.conf", 1)
	os.WriteFile(conf, []byte(src), 0644)
	sh, _ := FindShare(src, "a")
	sh.ByHand, sh.WriteUsers = true, nil
	changes, _ := ShareChanges(src, sh)
	out, _ := ApplyUpdateShare(src, sh)
	if _, noEffect, _, err := SideEffects(context.Background(), conf, out, ShareChange{Name: "a", Set: changes}); err != nil || !noEffect {
		t.Errorf("bob keeps his access and nobody is told: %v", err)
	}
}
