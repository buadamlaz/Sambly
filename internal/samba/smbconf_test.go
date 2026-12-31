package samba

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleConf = `[global]
   workgroup = NOVA
   server string = Sambly on %h

[homes]
   browseable = no

[Projects]
   path = /mnt/storage/projects
   comment = Code and scratch work
   browseable = yes
   read only = no
   valid users = alice, @family
   create mask = 0660
   directory mask = 0770

[Backups]
   path = /mnt/storage/backups
   read only = yes
   guest ok = yes
   valid users = @family
`

func TestListSharesSkipsReservedSections(t *testing.T) {
	shares := ListShares(sampleConf)
	if len(shares) != 2 {
		t.Fatalf("got %d shares, want 2 (global/homes must be excluded): %+v", len(shares), shares)
	}
	names := map[string]bool{}
	for _, s := range shares {
		names[s.Name] = true
	}
	if !names["Projects"] || !names["Backups"] {
		t.Fatalf("expected Projects and Backups, got %+v", names)
	}
}

func TestParseShareFields(t *testing.T) {
	sh, ok := FindShare(sampleConf, "Projects")
	if !ok {
		t.Fatal("Projects not found")
	}
	if sh.Path != "/mnt/storage/projects" {
		t.Errorf("path = %q", sh.Path)
	}
	if sh.Comment != "Code and scratch work" {
		t.Errorf("comment = %q", sh.Comment)
	}
	if !sh.Browseable {
		t.Error("expected browseable = true")
	}
	if sh.ReadOnly {
		t.Error("expected read only = false")
	}
	if sh.Guest {
		t.Error("expected guest = false (absent = Samba default no)")
	}
	if !sh.Enabled {
		t.Error("expected enabled = true (absent `available` = Samba default yes)")
	}
	want := []string{"alice", "@family"}
	if strings.Join(sh.ValidUsers, ",") != strings.Join(want, ",") {
		t.Errorf("valid users = %+v, want %+v", sh.ValidUsers, want)
	}
	if sh.Mode != "0770" {
		t.Errorf("mode = %q, want 0770 (from directory mask)", sh.Mode)
	}
}

func TestParseShareDefaultsWhenDirectiveAbsent(t *testing.T) {
	sh, ok := FindShare(sampleConf, "Backups")
	if !ok {
		t.Fatal("Backups not found")
	}
	if !sh.ReadOnly {
		t.Error("expected read only = true (explicit)")
	}
	if !sh.Guest {
		t.Error("expected guest = true (explicit)")
	}
	// No browseable line at all on this share -- Samba's default is yes.
	if !sh.Browseable {
		t.Error("expected browseable = true (absent = Samba default yes)")
	}
}

func TestApplyCreateAppendsAndPreservesRest(t *testing.T) {
	sh := Share{
		Name: "Media", Path: "/mnt/storage/media", Comment: "TV and movies",
		Enabled: true, Browseable: true, ReadOnly: true, Guest: true,
		ValidUsers: []string{"@family"}, Mode: "0770",
	}
	out := ApplyCreateShare(sampleConf, sh)

	if !strings.Contains(out, "[global]") || !strings.Contains(out, "workgroup = NOVA") {
		t.Error("global section must survive untouched")
	}
	if !strings.Contains(out, "[Projects]") || !strings.Contains(out, "valid users = alice, @family") {
		t.Error("existing Projects share must survive untouched")
	}
	if !strings.Contains(out, "[Media]") {
		t.Fatal("new Media share was not appended")
	}
	got, ok := FindShare(out, "Media")
	if !ok {
		t.Fatal("Media not parseable after append")
	}
	if got.Path != "/mnt/storage/media" || !got.Guest || !got.ReadOnly {
		t.Errorf("round-tripped Media share = %+v", got)
	}
}

// TestApplyCreateAuditUsesCurrentVfsOpNames guards against a real
// production incident: the operation names full_audit accepts are an
// exact-match, Samba-version-specific list (`man vfs_full_audit`), and
// a stale/misspelled one makes the module fail to load -- Samba then
// refuses every connection to the share, not just the audit feature.
// Confirmed live on Samba 4.17.12-Debian: "mkdir", "rename", "unlink"
// were renamed to "mkdirat", "renameat", "unlinkat" in a VFS refactor
// (unlinkat now covers what used to be two separate names, "unlink"
// and "rmdir"); "write" was never renamed.
func TestApplyCreateAuditUsesCurrentVfsOpNames(t *testing.T) {
	sh := Share{
		Name: "Media", Path: "/mnt/storage/media", Enabled: true,
		Browseable: true, ValidUsers: []string{"@family"}, Mode: "0770", Audit: true,
	}
	out := ApplyCreateShare(sampleConf, sh)

	if !strings.Contains(out, "full_audit:success = "+FullAuditSuccessOps) {
		t.Fatalf("expected the current full_audit:success op list, got:\n%s", out)
	}
	for _, stale := range []string{"= mkdir ", "rmdir", " rename ", " unlink "} {
		if strings.Contains(out, stale) {
			t.Fatalf("output still contains a stale (pre-VFS-refactor) op name %q:\n%s", stale, out)
		}
	}
}

func TestReadWriteListRoundTrip(t *testing.T) {
	sh := Share{
		Name: "Team", Path: "/mnt/storage/team", Enabled: true, Browseable: true, ReadOnly: true,
		ValidUsers: []string{"alice", "bob", "@editors"}, ReadUsers: []string{"bob"}, WriteUsers: []string{"@editors"},
		Mode: "0770",
	}
	out := ApplyCreateShare(sampleConf, sh)
	if !strings.Contains(out, "read list = bob") {
		t.Error("expected a rendered `read list` line")
	}
	if !strings.Contains(out, "write list = @editors") {
		t.Error("expected a rendered `write list` line")
	}
	got, ok := FindShare(out, "Team")
	if !ok {
		t.Fatal("Team not parseable after append")
	}
	if strings.Join(got.ReadUsers, ",") != "bob" {
		t.Errorf("read users = %+v, want [bob]", got.ReadUsers)
	}
	if strings.Join(got.WriteUsers, ",") != "@editors" {
		t.Errorf("write users = %+v, want [@editors]", got.WriteUsers)
	}

	// A share with neither override must render neither directive at all.
	plain := Share{Name: "Plain", Path: "/mnt/storage/plain", Enabled: true, Browseable: true, ReadOnly: true, ValidUsers: []string{"alice"}, Mode: "0770"}
	plainOut := ApplyCreateShare(sampleConf, plain)
	if strings.Contains(plainOut, "read list") || strings.Contains(plainOut, "write list") {
		t.Error("a share with no read/write overrides must not render either directive")
	}
}

func TestApplyUpdateOnlyChangesTargetBlock(t *testing.T) {
	sh, _ := FindShare(sampleConf, "Projects")
	sh.ReadOnly = true
	sh.Comment = "Now read-only"

	out, ok := ApplyUpdateShare(sampleConf, sh)
	if !ok {
		t.Fatal("applyUpdate reported Projects not found")
	}
	if !strings.Contains(out, "[Backups]") || !strings.Contains(out, "path = /mnt/storage/backups") {
		t.Error("Backups share must survive untouched")
	}
	if !strings.Contains(out, "[global]") {
		t.Error("global section must survive untouched")
	}
	updated, ok := FindShare(out, "Projects")
	if !ok {
		t.Fatal("Projects missing after update")
	}
	if !updated.ReadOnly || updated.Comment != "Now read-only" {
		t.Errorf("update did not apply: %+v", updated)
	}

	// The section must have been regenerated in place, not appended --
	// there should still be exactly one [Projects] header.
	if strings.Count(out, "[Projects]") != 1 {
		t.Errorf("expected exactly one [Projects] section, got %d", strings.Count(out, "[Projects]"))
	}
}

func TestApplyUpdateMissingShareReportsNotFound(t *testing.T) {
	_, ok := ApplyUpdateShare(sampleConf, Share{Name: "NoSuchShare", Path: "/mnt/x"})
	if ok {
		t.Fatal("expected ok=false for a share that doesn't exist")
	}
}

func TestApplyDeleteRemovesOnlyThatBlock(t *testing.T) {
	out, ok := ApplyDeleteShare(sampleConf, "backups") // case-insensitive on purpose
	if !ok {
		t.Fatal("applyDelete reported Backups not found")
	}
	if strings.Contains(out, "[Backups]") {
		t.Error("Backups section should be gone")
	}
	if !strings.Contains(out, "[Projects]") || !strings.Contains(out, "[global]") || !strings.Contains(out, "[homes]") {
		t.Error("every other section must survive untouched")
	}
}

// TestApplyCreateThenDeleteRoundTripsCleanly guards against a real
// production incident: creating a share and then deleting it again used
// to leave one orphaned blank line behind every single time, because the
// blank line separating a share from whatever precedes it is stored as
// *that other block's own* trailing content once parsed (splitBlocks
// attributes every line up to the next [section] header to whichever
// block is still open) -- so deleting only the new share's own block
// never removed it. Confirmed live: a production smb.conf that had been
// through many create/delete cycles during testing had accumulated
// several stray trailing blank lines after its last real share.
func TestApplyCreateThenDeleteRoundTripsCleanly(t *testing.T) {
	sh := Share{
		Name: "Media", Path: "/mnt/storage/media", Enabled: true,
		Browseable: true, ReadOnly: true, ValidUsers: []string{"@family"}, Mode: "0770",
	}
	created := ApplyCreateShare(sampleConf, sh)
	after, ok := ApplyDeleteShare(created, "Media")
	if !ok {
		t.Fatal("ApplyDeleteShare reported Media not found")
	}
	if after != sampleConf {
		t.Fatalf("create-then-delete did not round-trip cleanly.\n--- want ---\n%q\n--- got ---\n%q", sampleConf, after)
	}
}

// TestApplyCreateThenDeleteNeverAccumulatesAcrossCycles repeats the same
// create/delete cycle twice -- the exact repeated-testing scenario that
// produced the real accumulation. A fix that only worked for a single
// cycle (e.g. by coincidence of where the target block happened to sit)
// would still fail this.
func TestApplyCreateThenDeleteNeverAccumulatesAcrossCycles(t *testing.T) {
	sh := Share{Name: "Scratch", Path: "/mnt/storage/scratch", Enabled: true, Browseable: true, ValidUsers: []string{"alice"}, Mode: "0770"}
	content := sampleConf
	for i := 0; i < 2; i++ {
		created := ApplyCreateShare(content, sh)
		after, ok := ApplyDeleteShare(created, "Scratch")
		if !ok {
			t.Fatalf("cycle %d: ApplyDeleteShare reported Scratch not found", i)
		}
		if after != sampleConf {
			t.Fatalf("cycle %d: content drifted from the original.\n--- want ---\n%q\n--- got ---\n%q", i, sampleConf, after)
		}
		content = after
	}
}

func TestApplyDeleteMissingShareReportsNotFound(t *testing.T) {
	_, ok := ApplyDeleteShare(sampleConf, "NoSuchShare")
	if ok {
		t.Fatal("expected ok=false for a share that doesn't exist")
	}
}

func TestListSharesNeverSeesGlobalOrHomes(t *testing.T) {
	for _, sh := range ListShares(sampleConf) {
		if strings.EqualFold(sh.Name, "global") || strings.EqualFold(sh.Name, "homes") {
			t.Fatalf("reserved section %q leaked into ListShares", sh.Name)
		}
	}
}

func TestValidShareName(t *testing.T) {
	valid := []string{"Projects", "backup_2026", "media-share", "A"}
	invalid := []string{"", "has space", "slash/es", "@group", strings.Repeat("x", 33)}
	for _, v := range valid {
		if !ValidShareName(v) {
			t.Errorf("expected %q to be valid", v)
		}
	}
	for _, v := range invalid {
		if ValidShareName(v) {
			t.Errorf("expected %q to be invalid", v)
		}
	}
}

func TestValidShareMode(t *testing.T) {
	for _, v := range []string{"770", "0770", "644", "0644"} {
		if !ValidShareMode(v) {
			t.Errorf("expected %q to be valid", v)
		}
	}
	for _, v := range []string{"", "888", "77", "07700", "abcd"} {
		if ValidShareMode(v) {
			t.Errorf("expected %q to be invalid", v)
		}
	}
}

func TestPathAllowed(t *testing.T) {
	allowed := []string{"/home", "/mnt"}
	ok := []string{"/home", "/home/alice", "/mnt/storage/projects", "/mnt"}
	bad := []string{"/etc", "/etc/samba", "/mntevil/x", "/home/../etc", "/", ""}
	for _, p := range ok {
		if !PathAllowed(p, allowed) {
			t.Errorf("expected %q to be allowed", p)
		}
	}
	for _, p := range bad {
		if PathAllowed(p, allowed) {
			t.Errorf("expected %q to be rejected", p)
		}
	}
}

func TestPruneConfBackups(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "smb.conf")
	if err := os.WriteFile(configPath, []byte("[global]\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Two more backups than the cap, named so that a lexical sort gives
	// the opposite of their real age -- the name carries no date (see
	// newBackupPath), so pruning must go by mtime. An hour apart each,
	// which also makes them straddle a UTC midnight.
	total := DefaultConfBackups + 2
	base := time.Date(2026, 9, 11, 23, 0, 0, 0, time.UTC)
	names := make([]string, total) // index 0 = newest
	for i := range names {
		name := configPath + backupMarker + fmt.Sprintf("%03d", i) + backupSuffix
		if err := os.WriteFile(name, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		mt := base.Add(-time.Duration(i) * time.Hour)
		if err := os.Chtimes(name, mt, mt); err != nil {
			t.Fatal(err)
		}
		names[i] = name
	}

	check := func(keep int) {
		t.Helper()
		for i, name := range names {
			_, err := os.Stat(name)
			if survived, want := err == nil, i < keep; survived != want {
				t.Errorf("keep %d, backup %d (0 = newest): survived = %v, want %v", keep, i, survived, want)
			}
		}
	}
	pruneConfBackups(configPath)
	check(DefaultConfBackups)

	// The admin's own number, and one that must be ignored. Setting it
	// deletes nothing by itself.
	t.Cleanup(func() { confBackupKeep.Store(0) })
	SetConfBackupKeep(10)
	SetConfBackupKeep(0)
	check(DefaultConfBackups)
	pruneConfBackups(configPath)
	check(10)
}

// TestBackupsOutliveAShortEditingSession guards the reason the cap was
// raised: creating, updating, disabling, enabling and deleting a single
// share is 5 config writes, and the config from before that session must
// still be restorable afterwards.
func TestBackupsOutliveAShortEditingSession(t *testing.T) {
	if DefaultConfBackups < 10 {
		t.Fatalf("DefaultConfBackups = %d, too few to survive a short editing session", DefaultConfBackups)
	}
}

func TestGlobalDirectivesReadsExistingAndOmitsAbsent(t *testing.T) {
	d := GlobalDirectives(sampleConf)
	if d["workgroup"] != "NOVA" {
		t.Errorf("workgroup = %q, want NOVA", d["workgroup"])
	}
	if d["server string"] != "Sambly on %h" {
		t.Errorf("server string = %q, want %q", d["server string"], "Sambly on %h")
	}
	if _, ok := d["min protocol"]; ok {
		t.Errorf("min protocol should be absent, got %q", d["min protocol"])
	}
}

func TestApplySetGlobalDirectivesUpdatesInPlacePreservesRest(t *testing.T) {
	out := ApplySetGlobalDirectives(sampleConf, []Directive{{Key: "workgroup", Value: "ACME"}})

	d := GlobalDirectives(out)
	if d["workgroup"] != "ACME" {
		t.Fatalf("workgroup = %q, want ACME", d["workgroup"])
	}
	if d["server string"] != "Sambly on %h" {
		t.Errorf("unrelated global directive was disturbed: server string = %q", d["server string"])
	}
	// Every other block -- byte for byte -- must survive untouched,
	// exactly like a share update never touching another share's block.
	for _, want := range []string{
		"[homes]\n   browseable = no",
		"[Projects]\n   path = /mnt/storage/projects",
		"valid users = alice, @family",
		"[Backups]\n   path = /mnt/storage/backups",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected output to still contain %q, got:\n%s", want, out)
		}
	}
	shares := ListShares(out)
	if len(shares) != 2 {
		t.Fatalf("got %d shares after a global-only edit, want 2 (untouched)", len(shares))
	}
}

func TestApplySetGlobalDirectivesAppendsNewDirective(t *testing.T) {
	out := ApplySetGlobalDirectives(sampleConf, []Directive{{Key: "min protocol", Value: "SMB3"}})
	d := GlobalDirectives(out)
	if d["min protocol"] != "SMB3" {
		t.Fatalf("min protocol = %q, want SMB3", d["min protocol"])
	}
	if d["workgroup"] != "NOVA" {
		t.Errorf("existing directive lost: workgroup = %q", d["workgroup"])
	}
}

func TestApplySetGlobalDirectivesEmptyValueRemoves(t *testing.T) {
	out := ApplySetGlobalDirectives(sampleConf, []Directive{{Key: "workgroup", Value: ""}})
	d := GlobalDirectives(out)
	if _, ok := d["workgroup"]; ok {
		t.Fatalf("workgroup should have been removed, got %q", d["workgroup"])
	}
	if d["server string"] != "Sambly on %h" {
		t.Errorf("unrelated directive lost alongside the removed one: server string = %q", d["server string"])
	}
}

func TestApplySetGlobalDirectivesCreatesSectionWhenMissing(t *testing.T) {
	const noGlobal = "[Projects]\n   path = /mnt/storage/projects\n   valid users = alice\n"
	out := ApplySetGlobalDirectives(noGlobal, []Directive{{Key: "workgroup", Value: "ACME"}})
	d := GlobalDirectives(out)
	if d["workgroup"] != "ACME" {
		t.Fatalf("workgroup = %q, want ACME", d["workgroup"])
	}
	shares := ListShares(out)
	if len(shares) != 1 || shares[0].Name != "Projects" {
		t.Fatalf("expected the pre-existing Projects share to survive, got %+v", shares)
	}
}

func TestApplySetGlobalDirectivesDeterministicOrder(t *testing.T) {
	directives := []Directive{
		{Key: "log level", Value: "1"},
		{Key: "max log size", Value: "5000"},
		{Key: "interfaces", Value: "lo eth0"},
	}
	first := ApplySetGlobalDirectives(sampleConf, directives)
	for i := 0; i < 5; i++ {
		again := ApplySetGlobalDirectives(sampleConf, directives)
		if again != first {
			t.Fatalf("ApplySetGlobalDirectives is nondeterministic across identical calls:\n--- run 1 ---\n%s\n--- run %d ---\n%s", first, i+2, again)
		}
	}
}
