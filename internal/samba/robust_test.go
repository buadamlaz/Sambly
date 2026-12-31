package samba

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const handWritten = `[global]
   workgroup = W
   guest account = gast

[arsiv]
   ; eski sistemden
   path = /srv/arsiv
   Writeable = Yes
   public = yes
   hosts allow = 10.0.0. \\
      192.168.1.
   validusers = ali, gast
   inherit permissions = yes

# next one
[b]
   path = /srv/b
`

func TestToggleTouchesOnlyTheAvailableLine(t *testing.T) {
	src := strings.ReplaceAll(handWritten, `\\`, `\`)
	off, ok := ApplySetShareEnabled(src, "ARSIV", false)
	if !ok {
		t.Fatal("not found")
	}
	if sh, _ := FindShare(off, "arsiv"); sh.Enabled || !sh.Guest || sh.ReadOnly {
		t.Errorf("%+v", sh)
	}
	if strings.Replace(off, "   available = no\n", "", 1) != src {
		t.Errorf("more than one line changed:\n%s", off)
	}
	on, _ := ApplySetShareEnabled(off, "arsiv", true)
	if on != src {
		t.Errorf("off and on again is not the original:\n%s", on)
	}
}

func TestParseUnderstandsSynonymsAndContinuations(t *testing.T) {
	src := strings.ReplaceAll(handWritten, `\\`, `\`)
	sh, _ := FindShare(src, "arsiv")
	if sh.ReadOnly || !sh.Guest || len(sh.ValidUsers) != 1 || sh.ValidUsers[0] != "ali" {
		t.Errorf("%+v", sh)
	}
}

func TestEditKeepsUnknownSettings(t *testing.T) {
	src := strings.ReplaceAll(handWritten, `\\`, `\`)
	sh, _ := FindShare(src, "arsiv")
	sh.Comment = "yeni"
	sh.ByHand = true
	out, _ := ApplyUpdateShare(src, sh)
	for _, want := range []string{"hosts allow = 10.0.0. \\\n      192.168.1.", "inherit permissions = yes", "comment = yeni",
		"validusers = ali, gast", "; eski sistemden", "Writeable = Yes", "\n\n# next one\n[b]"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Replace(out, "   comment = yeni\n", "", 1) != src {
		t.Errorf("more than the comment changed:\n%s", out)
	}
	sh.ReadOnly = true
	if out, _ := ApplyUpdateShare(src, sh); strings.Contains(strings.ToLower(out), "writeable") {
		t.Error("the synonym must be replaced, not kept next to the new line")
	}
	again, _ := FindShare(out, "arsiv")
	again.ByHand = true
	twice, _ := ApplyUpdateShare(out, again)
	if twice != out {
		t.Errorf("not stable:\n%s", twice)
	}
}

func TestGlobalSynonymsAreReplaced(t *testing.T) {
	out := ApplySetGlobalDirectives("[global]\n   server min protocol = NT1\n   Debug Level = 5\n", []Directive{{"min protocol", "SMB2"}, {"log level", ""}})
	if strings.Contains(out, "NT1") || strings.Contains(out, "Debug") || !strings.Contains(out, "min protocol = SMB2") {
		t.Error(out)
	}
}

func TestGuestShareAdmitsGuests(t *testing.T) {
	out := strings.Join(renderShare(Share{Name: "x", Path: "/x", Guest: true, GuestAccount: "nobody"}), "\n")
	if strings.Contains(out, "valid users") {
		t.Error("a guest share without users is open to everyone")
	}
	out = strings.Join(renderShare(Share{Name: "x", Path: "/x", Guest: true, GuestAccount: "nobody", ValidUsers: []string{"ali"}}), "\n")
	if !strings.Contains(out, "valid users = ali, nobody") {
		t.Error(out)
	}
}

func TestRecycleBinIsSharedAndMaskIsSeparate(t *testing.T) {
	out := strings.Join(renderShare(Share{Name: "x", Path: "/x", ValidUsers: []string{"a"}, Mode: "0770", CreateMask: "0660", Recycle: true}), "\n")
	for _, want := range []string{"recycle:directory_mode = 0770", "recycle:subdir_mode = 0770", "recycle:keeptree = yes",
		"recycle:versions = yes", "create mask = 0660", "directory mask = 0770"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestClassifyTestparm(t *testing.T) {
	ok := classifyTestparm("Load smb config files from x\nUnknown parameter encountered: \"bogus\"\nIgnoring unknown parameter \"bogus\"\nLoaded services file OK.\nWeak crypto is allowed\n\nServer role: ROLE_STANDALONE\n", 0)
	if !ok.OK || len(ok.Errors) != 0 || len(ok.Warnings) != 1 || !strings.Contains(ok.Warnings[0], "bogus") {
		t.Errorf("%+v", ok)
	}
	bad := classifyTestparm("Load smb config files from x\nset_variable_helper(perhaps): value is not boolean!\nError loading services.\n", 1)
	if bad.OK || len(bad.Errors) != 2 || !strings.Contains(bad.Errors[0], "perhaps") {
		t.Errorf("%+v", bad)
	}
}

func TestShareRootStaysInsideAndLeavesAllowedRootsAlone(t *testing.T) {
	base := t.TempDir()
	os.Chmod(base, 0o755)
	outside := t.TempDir()
	os.Chmod(outside, 0o700)
	allowed := []string{base}
	gid := os.Getgid()

	if err := os.Symlink(outside, filepath.Join(base, "link")); err != nil {
		t.Skip(err)
	}
	for _, p := range []string{"link", "link/sub"} {
		if _, err := PrepareShareRoot(filepath.Join(base, p), "0770", gid, allowed); err != ErrPathSymlink {
			t.Errorf("%s: %v", p, err)
		}
	}
	if info, _ := os.Stat(outside); info.Mode().Perm() != 0o700 {
		t.Error("outside directory changed")
	}
	if _, err := PrepareShareRoot(outside, "0770", gid, allowed); err != ErrPathOutside {
		t.Error(err)
	}

	res, err := PrepareShareRoot(base, "0770", gid, allowed)
	if err != nil || !res.Untouched {
		t.Error(res, err)
	}
	if info, _ := os.Stat(base); info.Mode() != os.ModeDir|0o755 {
		t.Errorf("allowed root changed: %v", info.Mode())
	}

	res, err = PrepareShareRoot(filepath.Join(base, "a/b"), "0750", gid, allowed)
	if err != nil || !res.Created {
		t.Fatal(res, err)
	}
	if info, _ := os.Stat(filepath.Join(base, "a/b")); info.Mode() != os.ModeDir|os.ModeSetgid|0o750 {
		t.Errorf("mode %v", info.Mode())
	}
	os.WriteFile(filepath.Join(base, "f"), nil, 0o644)
	if _, err := PrepareShareRoot(filepath.Join(base, "f"), "0770", gid, allowed); err != ErrPathIsFile {
		t.Error(err)
	}
}

func TestAccessLevels(t *testing.T) {
	ctx := context.Background()
	sh := Share{Enabled: true, ValidUsers: []string{"a", "b", "c"}, ReadUsers: []string{"b"}, GuestAccount: "nobody"}
	for u, want := range map[string]AccessLevel{"a": WriteAccess, "b": ReadAccess, "x": NoAccess, "nobody": NoAccess} {
		if got := Access(ctx, sh, u); got != want {
			t.Errorf("%s: %v", u, got)
		}
	}
	sh.ReadOnly, sh.WriteUsers = true, []string{"c"}
	if Access(ctx, sh, "a") != ReadAccess || Access(ctx, sh, "c") != WriteAccess {
		t.Error("read-only share")
	}
	sh.Enabled = false
	if Access(ctx, sh, "c") != NoAccess {
		t.Error("disabled share")
	}
}

func TestTimesUseTheServerZone(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	loc, err := time.LoadLocation("Europe/Istanbul")
	if err != nil {
		t.Skip(err)
	}
	time.Local = loc
	want := time.Date(2026, 9, 14, 18, 23, 56, 0, time.UTC)
	for _, s := range []string{"Mon Sep 14 09:23:56 PM 2026 +03", "Mon Sep 14 21:23:56 2026 +03", "Mon Sep 14 21:23:56 2026"} {
		if got := parseCtime(s); !got.Equal(want) {
			t.Errorf("%s: %v", s, got.UTC())
		}
	}
	if got := parsePdbeditTime("Mon, 14 Sep 2026 21:23:56 +03"); !got.Equal(want) {
		t.Errorf("pdbedit: %v", got.UTC())
	}
}

func TestLogViewerSurvivesAnEndlessLine(t *testing.T) {
	log := "[2026/09/14 21:23:56.1,  0] a.c:1(f)\n  " + strings.Repeat("x", 3<<20) + "\n[2026/09/14 21:23:57.1,  0] a.c:2(g)\n  second\n"
	got := parseSmbdLog([]byte(log))
	if len(got) != 2 || got[1].Message != "second" || len(got[0].Message) > 70000 {
		t.Errorf("%d entries", len(got))
	}
}

func TestSystemDirsKeepTheirOwner(t *testing.T) {
	for p, want := range map[string]bool{
		"/": true, "/etc": true, "/etc/samba/": true, "/home": true, "/var/www": true, "/var/lib/x/y": true, "/usr/share/z": true,
		"/home/ali": false, "/srv/samba": false, "/mnt/disk1": false, "/data": false, "/etcetera": false, "/var/www/site": false, "": false,
	} {
		if SystemDir(p) != want {
			t.Errorf("%q", p)
		}
	}
	before, err := os.Stat("/etc")
	if err != nil {
		t.Skip(err)
	}
	res, err := PrepareShareRoot("/etc", "0770", os.Getgid(), []string{"/"})
	after, _ := os.Stat("/etc")
	if err != nil || !res.Untouched || after.Mode() != before.Mode() {
		t.Error(res, err, after.Mode())
	}
	dir := t.TempDir()
	res, err = PrepareShareRoot(filepath.Join(dir, "s"), "0750", os.Getgid(), []string{"/"})
	if info, _ := os.Stat(filepath.Join(dir, "s")); err != nil || !res.Created || info.Mode().Perm() != 0o750 {
		t.Error(res, err)
	}
}
