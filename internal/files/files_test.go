package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupRoot(t *testing.T) (string, []string) {
	root := t.TempDir()
	allowed := []string{root}
	return root, allowed
}

// TestStatOnAllowedRootItself guards against a real bug found via live
// testing: resolveEntry checks the *parent* of its target against
// allowedDirs, but an allowed root's own parent is, by definition, never
// itself in allowedDirs -- so Stat (and therefore GET /api/v1/files/stat,
// which the share wizard's path-exists check now calls) on the
// configured root directory itself always 403'd, even though the root is
// exactly as allowed as anything under it.
func TestStatOnAllowedRootItself(t *testing.T) {
	root, allowed := setupRoot(t)
	if _, err := Stat(root, allowed); err != nil {
		t.Errorf("expected Stat on the allowed root itself to succeed, got %v", err)
	}
}

// TestMutationsStillRefuseTheAllowedRootItself is the other half of the
// fix above: Stat gets a dedicated bypass for the allowed-root case, but
// Delete/Rename must NOT get the same treatment -- resolveEntry's
// ancestor check is the only thing stopping a raw API call from deleting
// or renaming an entire configured allowed root (os.RemoveAll(root) is
// not a mistake to make twice).
func TestMutationsStillRefuseTheAllowedRootItself(t *testing.T) {
	root, allowed := setupRoot(t)
	if err := Delete(root, allowed); err != ErrNotAllowed {
		t.Errorf("expected Delete on the allowed root itself to be refused, got %v", err)
	}
	if err := Rename(root, "renamed", allowed); err != ErrNotAllowed {
		t.Errorf("expected Rename on the allowed root itself to be refused, got %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("the allowed root must still exist after the refused Delete: %v", err)
	}
}

func TestListSortsDirsFirstThenName(t *testing.T) {
	root, allowed := setupRoot(t)
	for _, name := range []string{"zeta.txt", "alpha.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "beta-dir"), 0755); err != nil {
		t.Fatal(err)
	}

	entries, err := List(root, allowed)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected 3 entries, got %d: %+v", len(entries), entries)
	}
	if !entries[0].IsDir || entries[0].Name != "beta-dir" {
		t.Errorf("expected beta-dir first, got %+v", entries[0])
	}
	if entries[1].Name != "alpha.txt" || entries[2].Name != "zeta.txt" {
		t.Errorf("expected alpha.txt then zeta.txt, got %s, %s", entries[1].Name, entries[2].Name)
	}
}

func TestListRejectsOutsideAllowedDirs(t *testing.T) {
	_, allowed := setupRoot(t)
	other := t.TempDir()
	if _, err := List(other, allowed); err != ErrNotAllowed {
		t.Errorf("expected ErrNotAllowed, got %v", err)
	}
}

func TestMkdirAndCollision(t *testing.T) {
	root, allowed := setupRoot(t)
	if err := Mkdir(root, "newdir", allowed); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(root, "newdir"))
	if err != nil || !info.IsDir() {
		t.Fatalf("expected newdir to exist as a directory: %v", err)
	}
	if err := Mkdir(root, "newdir", allowed); err != ErrExists {
		t.Errorf("expected ErrExists on collision, got %v", err)
	}
}

func TestMkdirRejectsInvalidName(t *testing.T) {
	root, allowed := setupRoot(t)
	for _, bad := range []string{"", ".", "..", "a/b", "a\\b"} {
		if err := Mkdir(root, bad, allowed); err != ErrInvalidName {
			t.Errorf("Mkdir(%q): expected ErrInvalidName, got %v", bad, err)
		}
	}
}

func TestDeleteFileAndDirectory(t *testing.T) {
	root, allowed := setupRoot(t)
	filePath := filepath.Join(root, "f.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Delete(filePath, allowed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Error("expected file to be gone")
	}

	dirPath := filepath.Join(root, "d")
	if err := os.MkdirAll(filepath.Join(dirPath, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := Delete(dirPath, allowed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dirPath); !os.IsNotExist(err) {
		t.Error("expected directory to be gone")
	}
}

func TestRenameAndCollision(t *testing.T) {
	root, allowed := setupRoot(t)
	src := filepath.Join(root, "old.txt")
	if err := os.WriteFile(src, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "taken.txt"), []byte("y"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Rename(src, "taken.txt", allowed); err != ErrExists {
		t.Errorf("expected ErrExists, got %v", err)
	}
	if err := Rename(src, "new.txt", allowed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); err != nil {
		t.Errorf("expected new.txt to exist: %v", err)
	}
}

func TestCopyFileAndDirectory(t *testing.T) {
	root, allowed := setupRoot(t)
	srcDir := filepath.Join(root, "src")
	if err := os.MkdirAll(filepath.Join(srcDir, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "nested", "b.txt"), []byte("world"), 0644); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(root, "dst")
	if err := os.Mkdir(dstDir, 0755); err != nil {
		t.Fatal(err)
	}

	if err := Copy(srcDir, dstDir, "", allowed); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(dstDir, "src")
	data, err := os.ReadFile(filepath.Join(copied, "a.txt"))
	if err != nil || string(data) != "hello" {
		t.Errorf("expected copied a.txt with contents 'hello', got %q, err=%v", data, err)
	}
	data2, err := os.ReadFile(filepath.Join(copied, "nested", "b.txt"))
	if err != nil || string(data2) != "world" {
		t.Errorf("expected copied nested/b.txt with contents 'world', got %q, err=%v", data2, err)
	}
	// original must be untouched
	if _, err := os.Stat(filepath.Join(srcDir, "a.txt")); err != nil {
		t.Errorf("expected source to survive a copy: %v", err)
	}
}

func TestCopyRefusesCollision(t *testing.T) {
	root, allowed := setupRoot(t)
	srcFile := filepath.Join(root, "a.txt")
	if err := os.WriteFile(srcFile, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(root, "dst")
	if err := os.Mkdir(dstDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "a.txt"), []byte("y"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Copy(srcFile, dstDir, "", allowed); err != ErrExists {
		t.Errorf("expected ErrExists, got %v", err)
	}
}

// TestCopyWithNameOverride exercises the file browser's own "pasted into
// the source's own folder" case: the destination collides with the
// source itself, so the caller supplies an alternate name instead of
// retrying with the default (which would always collide).
func TestCopyWithNameOverride(t *testing.T) {
	root, allowed := setupRoot(t)
	srcFile := filepath.Join(root, "a.txt")
	if err := os.WriteFile(srcFile, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Copy(srcFile, root, "a (copy).txt", allowed); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "a (copy).txt"))
	if err != nil || string(data) != "x" {
		t.Errorf("expected 'a (copy).txt' with contents 'x', got %q, err=%v", data, err)
	}
	if _, err := os.Stat(srcFile); err != nil {
		t.Errorf("expected source to survive a copy: %v", err)
	}
	if err := Copy(srcFile, root, "not/a/leaf", allowed); err != ErrInvalidName {
		t.Errorf("expected ErrInvalidName for a name containing a path separator, got %v", err)
	}
}

func TestMoveWithinSameRoot(t *testing.T) {
	root, allowed := setupRoot(t)
	srcFile := filepath.Join(root, "a.txt")
	if err := os.WriteFile(srcFile, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(root, "dst")
	if err := os.Mkdir(dstDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := Move(srcFile, dstDir, allowed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(srcFile); !os.IsNotExist(err) {
		t.Error("expected source to be gone after move")
	}
	if data, err := os.ReadFile(filepath.Join(dstDir, "a.txt")); err != nil || string(data) != "hello" {
		t.Errorf("expected moved file at destination, got %q, err=%v", data, err)
	}
}

func TestResolveUploadDirCreatesNestedPath(t *testing.T) {
	root, allowed := setupRoot(t)
	dir, err := ResolveUploadDir(root, "a/b/c", allowed)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Clean(dir) != filepath.Join(root, "a", "b", "c") {
		t.Errorf("expected %s, got %s", filepath.Join(root, "a", "b", "c"), dir)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("expected nested directory to exist: %v", err)
	}
}

func TestResolveUploadDirRejectsTraversal(t *testing.T) {
	root, allowed := setupRoot(t)
	if _, err := ResolveUploadDir(root, "../escape", allowed); err != ErrInvalidName {
		t.Errorf("expected ErrInvalidName, got %v", err)
	}
}

func TestWriteUploadRefusesOverwrite(t *testing.T) {
	root, allowed := setupRoot(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	err := WriteUpload(root, "a.txt", nil, false, allowed)
	if err != ErrExists {
		t.Errorf("expected ErrExists, got %v", err)
	}
}

func TestWriteUploadOverwrite(t *testing.T) {
	root, allowed := setupRoot(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := WriteUpload(root, "a.txt", strings.NewReader("new"), true, allowed); err != nil {
		t.Fatalf("WriteUpload with overwrite: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Errorf("expected overwritten content %q, got %q", "new", got)
	}
}

func TestSymlinkEscapeIsRejected(t *testing.T) {
	root, allowed := setupRoot(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("nope"), 0644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "escape")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlink creation not permitted in this environment: %v", err)
	}

	// Listing straight into the symlink must be refused -- it's a symlink
	// itself at the leaf.
	if _, err := List(linkPath, allowed); err != ErrIsSymlink {
		t.Errorf("expected ErrIsSymlink listing the symlink directly, got %v", err)
	}

	// A real subdirectory reached only by walking through that symlink
	// must also be refused -- filepath.EvalSymlinks must catch it as an
	// ancestor, not just a leaf.
	nested := filepath.Join(linkPath, "nested")
	if err := os.Mkdir(filepath.Join(outside, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := List(nested, allowed); err == nil {
		t.Error("expected an error walking through a symlinked ancestor, got nil")
	}

	// A FILE reached the same way must be refused with the same error as
	// the directory case above -- not ErrNotDir, which would leak that the
	// target exists and is a file (a directory-vs-file oracle for
	// arbitrary host paths) to anyone who can plant a symlink inside an
	// allowed dir. Both cases report ErrIsSymlink (not the generic
	// ErrNotAllowed) since resolveDir can tell for certain a symlink is
	// involved here -- clean already passed the lexical allowed() check,
	// so only ancestor symlink resolution could make the real path fail it.
	if _, err := resolveDir(filepath.Join(linkPath, "secret.txt"), allowed); err != ErrIsSymlink {
		t.Errorf("expected ErrIsSymlink walking through a symlinked ancestor to a file, got %v", err)
	}
}

func TestDeleteCannotEscapeViaParentSymlink(t *testing.T) {
	root, allowed := setupRoot(t)
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep me"), 0644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "escape")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlink creation not permitted in this environment: %v", err)
	}

	if err := Delete(filepath.Join(linkPath, "victim.txt"), allowed); err == nil {
		t.Error("expected deleting through a symlinked ancestor to be refused")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Errorf("victim file must survive: %v", err)
	}
}

// TestNulByteInPathIsRejectedCleanly guards against a real bug: a NUL
// byte embedded in a path (reachable via a JSON body's \u0000 escape)
// isn't rejected by filepath.Clean/IsAbs, so it used to sail through the
// allowed-dirs check and only fail once it reached a real os.* syscall,
// as a raw, unrecognized *PathError the HTTP layer turned into a 500.
// It must now be caught lexically, before any disk access, as its own
// distinct ErrInvalidPath.
func TestNulByteInPathIsRejectedCleanly(t *testing.T) {
	root, allowed := setupRoot(t)
	bad := root + "/\x00etc/passwd"
	if _, err := List(bad, allowed); err != ErrInvalidPath {
		t.Errorf("List with an embedded NUL byte: expected ErrInvalidPath, got %v", err)
	}
	if _, err := Stat(bad, allowed); err != ErrInvalidPath {
		t.Errorf("Stat with an embedded NUL byte: expected ErrInvalidPath, got %v", err)
	}
	if err := Mkdir(bad, "newdir", allowed); err != ErrInvalidPath {
		t.Errorf("Mkdir with an embedded NUL byte in dir: expected ErrInvalidPath, got %v", err)
	}
	if err := Delete(bad, allowed); err != ErrInvalidPath {
		t.Errorf("Delete with an embedded NUL byte: expected ErrInvalidPath, got %v", err)
	}
}

// TestOversizedNameIsRejectedCleanly guards against a real bug: a name
// longer than a real filesystem's per-component limit (255 bytes on
// ext4/most Linux filesystems) used to reach a real os.Lstat/os.OpenFile
// call and fail with a raw ENAMETOOLONG the HTTP layer didn't recognize
// as anything but an internal_error. validLeafName must now reject it
// before any of Mkdir/Touch/Rename/Copy's override name ever touch disk.
func TestOversizedNameIsRejectedCleanly(t *testing.T) {
	root, allowed := setupRoot(t)
	tooLong := strings.Repeat("a", maxNameBytes+1)

	if err := Mkdir(root, tooLong, allowed); err != ErrInvalidName {
		t.Errorf("Mkdir with an oversized name: expected ErrInvalidName, got %v", err)
	}
	if err := Touch(root, tooLong, allowed); err != ErrInvalidName {
		t.Errorf("Touch with an oversized name: expected ErrInvalidName, got %v", err)
	}

	src := filepath.Join(root, "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Rename(src, tooLong, allowed); err != ErrInvalidName {
		t.Errorf("Rename to an oversized name: expected ErrInvalidName, got %v", err)
	}
	if err := Copy(src, root, tooLong, allowed); err != ErrInvalidName {
		t.Errorf("Copy with an oversized override name: expected ErrInvalidName, got %v", err)
	}

	// A name right at the limit must still work -- this isn't rejecting
	// everything long, just the genuinely oversized case.
	atLimit := strings.Repeat("b", maxNameBytes)
	if err := Mkdir(root, atLimit, allowed); err != nil {
		t.Errorf("Mkdir with a name exactly at the limit: expected success, got %v", err)
	}
}

// TestOversizedSegmentInLookupPathIsRejectedCleanly guards against a real
// bug found by a live security pass: List/Stat on an *existing* path never
// goes through validLeafName (that only runs when a name is being freshly
// chosen, e.g. Mkdir/Rename), so a path whose segment is chosen by the
// caller rather than validated on creation -- reachable via a plain
// GET ?path= query param -- used to reach a real os.Lstat and fail with a
// raw ENAMETOOLONG, an error cleanAbs's NUL-byte check didn't recognize,
// surfacing as a 500 instead of a clean 400.
func TestOversizedSegmentInLookupPathIsRejectedCleanly(t *testing.T) {
	root, allowed := setupRoot(t)
	tooLong := root + "/" + strings.Repeat("a", maxNameBytes+1)

	if _, err := List(tooLong, allowed); err != ErrInvalidPath {
		t.Errorf("List with an oversized path segment: expected ErrInvalidPath, got %v", err)
	}
	if _, err := Stat(tooLong, allowed); err != ErrInvalidPath {
		t.Errorf("Stat with an oversized path segment: expected ErrInvalidPath, got %v", err)
	}
}

// TestTargetAuthorizationChecksBeforeFieldWellFormedness guards against
// the ordering bug a security review found: several mutating operations
// used to validate an unrelated field's mere well-formedness (a new
// name, a permission mode, an edit's content size) BEFORE resolving and
// authorizing the actual target path/directory. That let a caller
// probing a disallowed or nonexistent target mask the real
// ErrNotAllowed/ErrNotFound behind a deliberately malformed secondary
// field, and conversely learn that field's validity for a target it was
// never authorized to touch. Every case below uses a target outside
// allowedDirs together with a field that would otherwise fail its own
// check first -- the target's ErrNotAllowed must always win.
func TestTargetAuthorizationChecksBeforeFieldWellFormedness(t *testing.T) {
	root, allowed := setupRoot(t)
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "f.txt")
	if err := os.WriteFile(outsideFile, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	badName := "not/a/leaf" // would otherwise fail validLeafName

	if err := Mkdir(outsideDir, badName, allowed); err != ErrNotAllowed {
		t.Errorf("Mkdir on a disallowed dir with a bad name: expected ErrNotAllowed, got %v", err)
	}
	if err := Touch(outsideDir, badName, allowed); err != ErrNotAllowed {
		t.Errorf("Touch on a disallowed dir with a bad name: expected ErrNotAllowed, got %v", err)
	}
	if err := Rename(outsideFile, badName, allowed); err != ErrNotAllowed {
		t.Errorf("Rename on a disallowed path with a bad new name: expected ErrNotAllowed, got %v", err)
	}
	if err := Compress([]string{outsideFile}, outsideDir, badName+".zip", allowed); err != ErrNotAllowed {
		t.Errorf("Compress into a disallowed dir with a bad name: expected ErrNotAllowed, got %v", err)
	}
	if err := SetPermissions(outsideFile, "99", "", allowed); err != ErrNotAllowed {
		t.Errorf("SetPermissions on a disallowed path with a bad mode: expected ErrNotAllowed, got %v", err)
	}
	if _, err := WriteText(outsideFile, strings.Repeat("x", MaxEditableSize+1), "", allowed); err != ErrNotAllowed {
		t.Errorf("WriteText on a disallowed path with oversized content: expected ErrNotAllowed, got %v", err)
	}

	// Copy: the destination directory's own authorization must win over
	// the override name's well-formedness too. The source is inside
	// allowedDirs and real, so only dstDir's check is under test here.
	src := filepath.Join(root, "src.txt")
	if err := os.WriteFile(src, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Copy(src, outsideDir, badName, allowed); err != ErrNotAllowed {
		t.Errorf("Copy into a disallowed dstDir with a bad override name: expected ErrNotAllowed, got %v", err)
	}
}
