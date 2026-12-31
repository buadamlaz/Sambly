package files

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestParseModeAcceptsValidOctal(t *testing.T) {
	cases := map[string]os.FileMode{
		"755":  0755,
		"0755": 0755,
		"644":  0644,
		"0":    0,
		"7":    07,
	}
	for in, want := range cases {
		got, err := parseMode(in)
		if err != nil {
			t.Errorf("parseMode(%q): unexpected error %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("parseMode(%q) = %o, want %o", in, got, want)
		}
	}
}

// Guards against this endpoint ever being usable to plant a setuid/setgid/
// sticky bit, or pretending it did.
func TestParseModeRejectsInvalid(t *testing.T) {
	for _, in := range []string{"", "8", "999", "12345", "-1", "0x7", "abc", "4755", "2770", "1777"} {
		if _, err := parseMode(in); err != ErrInvalidMode {
			t.Errorf("parseMode(%q): expected ErrInvalidMode, got %v", in, err)
		}
	}
}

// TestSetPermissionsRejectsWorldWritableMode also proves the path is
// resolved (and must be real/allowed) before mode is even looked at --
// deliberately the opposite order from an earlier version of this test:
// checking mode's mere well-formedness before the target's own
// authorization/existence would let a caller probing a disallowed or
// nonexistent path mask that behind a deliberately bad mode instead.
func TestSetPermissionsRejectsWorldWritableMode(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "f.txt")
	if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"0777", "0002", "0006"} {
		if err := SetPermissions(p, mode, "", allowed); err != ErrWorldWritable {
			t.Errorf("SetPermissions with mode %q: expected ErrWorldWritable, got %v", mode, err)
		}
	}
	// A disallowed path must fail with ErrNotAllowed, not silently reveal
	// ErrWorldWritable for a target this caller was never authorized to
	// touch in the first place.
	if err := SetPermissions("/does/not/matter", "0777", "", allowed); err != ErrNotAllowed {
		t.Errorf("SetPermissions on a disallowed path: expected ErrNotAllowed, got %v", err)
	}
}

func TestSetPermissionsRejectsInvalidMode(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "f.txt")
	if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SetPermissions(p, "99", "", allowed); err != ErrInvalidMode {
		t.Errorf("expected ErrInvalidMode, got %v", err)
	}
	if err := SetPermissions("/does/not/matter", "99", "", allowed); err != ErrNotAllowed {
		t.Errorf("SetPermissions on a disallowed path: expected ErrNotAllowed, got %v", err)
	}
}

// TestSetPermissionsRejectsUnresolvableOwner uses a mode deliberately
// different from the file's starting mode, and re-stats afterward, so a
// pass actually proves the mode was left untouched -- not merely that it
// was (harmlessly) set back to the value it already had.
func TestSetPermissionsRejectsUnresolvableOwner(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "f.txt")
	if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SetPermissions(p, "0600", "no-such-user-here", allowed); err != ErrInvalidOwner {
		t.Errorf("expected ErrInvalidOwner, got %v", err)
	}
	if runtime.GOOS == "linux" {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0644 {
			t.Errorf("a rejected owner must not partially apply the mode change; expected 0644, got %o", info.Mode().Perm())
		}
	}
}

func TestSetPermissionsChangesModeOnAFile(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "f.txt")
	if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SetPermissions(p, "0600", "", allowed); err != nil {
		t.Fatalf("SetPermissions: %v", err)
	}
	if runtime.GOOS == "linux" {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Errorf("expected mode 0600, got %o", info.Mode().Perm())
		}
	}
}

// TestSetPermissionsRecursesIntoDirectory guards the design's own
// "changes apply recursively to directories" note.
func TestSetPermissionsRecursesIntoDirectory(t *testing.T) {
	root, allowed := setupRoot(t)
	dir := filepath.Join(root, "d")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(dir, "child.txt")
	if err := os.WriteFile(child, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := SetPermissions(dir, "0700", "", allowed); err != nil {
		t.Fatalf("SetPermissions: %v", err)
	}
	if runtime.GOOS == "linux" {
		info, err := os.Stat(child)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0700 {
			t.Errorf("expected the child's mode to also become 0700, got %o", info.Mode().Perm())
		}
	}
}

func TestSetPermissionsRefusesSymlinkEntry(t *testing.T) {
	root, allowed := setupRoot(t)
	target := filepath.Join(root, "target.txt")
	if err := os.WriteFile(target, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink creation not permitted in this environment: %v", err)
	}
	if err := SetPermissions(link, "0600", "", allowed); err != ErrIsSymlink {
		t.Errorf("expected ErrIsSymlink, got %v", err)
	}
}

// TestSetPermissionsSkipsSymlinkedDescendant proves a recursive chmod
// never reaches through a symlink found while descending -- the same
// boundary Copy/Move/OpenForDownload already enforce elsewhere in this
// package.
func TestSetPermissionsSkipsSymlinkedDescendant(t *testing.T) {
	root, allowed := setupRoot(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "d")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink creation not permitted in this environment: %v", err)
	}
	if err := SetPermissions(dir, "0700", "", allowed); err != nil {
		t.Fatalf("SetPermissions: %v", err)
	}
	info, err := os.Stat(victim)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("a file reached only through a symlink must be untouched, got mode %o", info.Mode().Perm())
	}
}
