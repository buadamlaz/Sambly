package files

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestCompressAndExtractRoundTrip(t *testing.T) {
	root, allowed := setupRoot(t)

	sub := filepath.Join(root, "topfolder")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("hello a"), 0644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(sub, "sub")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "b.txt"), []byte("hello b"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "loose.txt"), []byte("loose"), 0644); err != nil {
		t.Fatal(err)
	}

	// Compress both into one archive, then delete the originals so
	// extraction writes into genuinely empty space -- proving the
	// round-trip, not just that the untouched originals are still there.
	if err := Compress([]string{sub, filepath.Join(root, "loose.txt")}, root, "Bundle.zip", allowed); err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "loose.txt")); err != nil {
		t.Fatal(err)
	}

	if _, err := Extract(filepath.Join(root, "Bundle.zip"), nil, allowed); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(root, "topfolder", "a.txt"))
	if err != nil || string(got) != "hello a" {
		t.Errorf("topfolder/a.txt round-trip failed: %q, err=%v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(root, "topfolder", "sub", "b.txt"))
	if err != nil || string(got) != "hello b" {
		t.Errorf("topfolder/sub/b.txt round-trip failed: %q, err=%v", got, err)
	}
	got, err = os.ReadFile(filepath.Join(root, "loose.txt"))
	if err != nil || string(got) != "loose" {
		t.Errorf("loose.txt round-trip failed: %q, err=%v", got, err)
	}
}

// TestExtractDoesNotDoubleNestASingleFolder guards a real bug found via
// live testing: Compress puts a compressed folder under its own name as
// the archive's one top-level entry, so an earlier version of Extract that
// always created an extra wrapper folder named after the archive ended up
// nesting the folder inside a second copy of itself
// (topfolder/topfolder/a.txt instead of topfolder/a.txt). "Extract here"
// must reproduce the original layout exactly.
func TestExtractDoesNotDoubleNestASingleFolder(t *testing.T) {
	root, allowed := setupRoot(t)
	sub := filepath.Join(root, "topfolder")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("hello a"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Compress([]string{sub}, root, "topfolder.zip", allowed); err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if err := os.RemoveAll(sub); err != nil {
		t.Fatal(err)
	}

	if _, err := Extract(filepath.Join(root, "topfolder.zip"), nil, allowed); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "topfolder", "topfolder")); !os.IsNotExist(err) {
		t.Fatal("extraction double-nested the folder inside a second copy of itself")
	}
	got, err := os.ReadFile(filepath.Join(root, "topfolder", "a.txt"))
	if err != nil || string(got) != "hello a" {
		t.Errorf("topfolder/a.txt round-trip failed: %q, err=%v", got, err)
	}
}

func TestCompressRefusesExistingName(t *testing.T) {
	root, allowed := setupRoot(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Archive.zip"), []byte("already here"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Compress([]string{filepath.Join(root, "a.txt")}, root, "Archive.zip", allowed); err != ErrExists {
		t.Errorf("expected ErrExists, got %v", err)
	}
}

func TestCompressRejectsNonZipName(t *testing.T) {
	root, allowed := setupRoot(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Compress([]string{filepath.Join(root, "a.txt")}, root, "Archive.tar.gz", allowed); err != ErrInvalidName {
		t.Errorf("expected ErrInvalidName for a non-.zip name, got %v", err)
	}
}

func TestExtractRejectsNonZipFile(t *testing.T) {
	root, allowed := setupRoot(t)
	notZip := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(notZip, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(notZip, nil, allowed); err != ErrNotZip {
		t.Errorf("expected ErrNotZip, got %v", err)
	}
}

// TestExtractRejectsTopLevelCollision guards the no-renames case: a
// colliding top-level name comes back as a reported conflict rather than
// a hard failure, and nothing is written or overwritten.
func TestExtractRejectsTopLevelCollision(t *testing.T) {
	root, allowed := setupRoot(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Compress([]string{filepath.Join(root, "a.txt")}, root, "Archive.zip", allowed); err != nil {
		t.Fatal(err)
	}
	// a.txt is still sitting right there (Compress never removes its
	// sources) -- extracting "here" must refuse rather than overwrite it.
	conflicts, err := Extract(filepath.Join(root, "Archive.zip"), nil, allowed)
	if err != nil {
		t.Fatalf("expected a reported conflict, not an error: %v", err)
	}
	if len(conflicts) != 1 || conflicts[0] != "a.txt" {
		t.Errorf("conflicts = %v, want [a.txt]", conflicts)
	}
	got, readErr := os.ReadFile(filepath.Join(root, "a.txt"))
	if readErr != nil || string(got) != "x" {
		t.Errorf("the colliding original must survive untouched: %q, err=%v", got, readErr)
	}
}

// TestExtractAcceptsRenameForTopLevelCollision covers the retry path a
// caller takes after TestExtractRejectsTopLevelCollision's conflict --
// an explicit rename for the colliding name lets the archive's content
// land under a different name instead of a dead end.
func TestExtractAcceptsRenameForTopLevelCollision(t *testing.T) {
	root, allowed := setupRoot(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Compress([]string{filepath.Join(root, "a.txt")}, root, "Archive.zip", allowed); err != nil {
		t.Fatal(err)
	}
	// Overwrite the original so the two are distinguishable after
	// extraction -- proves the renamed copy is the archive's own content,
	// not a coincidence.
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed after compress"), 0644); err != nil {
		t.Fatal(err)
	}

	conflicts, err := Extract(filepath.Join(root, "Archive.zip"), map[string]string{"a.txt": "a (copy).txt"}, allowed)
	if err != nil {
		t.Fatalf("Extract with rename: %v", err)
	}
	if len(conflicts) != 0 {
		t.Fatalf("expected no conflicts once the collision is renamed, got %v", conflicts)
	}
	original, err := os.ReadFile(filepath.Join(root, "a.txt"))
	if err != nil || string(original) != "changed after compress" {
		t.Errorf("the original must survive untouched: %q, err=%v", original, err)
	}
	renamed, err := os.ReadFile(filepath.Join(root, "a (copy).txt"))
	if err != nil || string(renamed) != "original" {
		t.Errorf("the renamed extraction should carry the archive's own content: %q, err=%v", renamed, err)
	}
}

// TestExtractRenameThatAlsoCollidesIsReported covers a caller's rename
// guess itself already existing -- must come back as the same original
// name in conflicts again (for another retry), not silently overwrite it
// or succeed incorrectly.
func TestExtractRenameThatAlsoCollidesIsReported(t *testing.T) {
	root, allowed := setupRoot(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Compress([]string{filepath.Join(root, "a.txt")}, root, "Archive.zip", allowed); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a (copy).txt"), []byte("also taken"), 0644); err != nil {
		t.Fatal(err)
	}

	conflicts, err := Extract(filepath.Join(root, "Archive.zip"), map[string]string{"a.txt": "a (copy).txt"}, allowed)
	if err != nil {
		t.Fatalf("expected a reported conflict, not an error: %v", err)
	}
	if len(conflicts) != 1 || conflicts[0] != "a.txt" {
		t.Errorf("conflicts = %v, want [a.txt] (reported by its original name, not the failed rename)", conflicts)
	}
}

// TestExtractRejectsZipSlip hand-crafts a malicious archive whose single
// entry's name tries to escape the destination folder via "../" -- exactly
// the "zip slip" attack the design note ("paths that escape the current
// folder are rejected") calls out. Extract must refuse it and must not
// write the entry anywhere on disk.
func TestExtractRejectsZipSlip(t *testing.T) {
	root, allowed := setupRoot(t)
	archivePath := filepath.Join(root, "evil.zip")
	writeRawZip(t, archivePath, map[string]string{
		"../../escaped.txt": "should never land on disk",
	})

	_, err := Extract(archivePath, nil, allowed)
	if err != ErrArchiveUnsafe {
		t.Fatalf("expected ErrArchiveUnsafe, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(root), "escaped.txt")); !os.IsNotExist(statErr) {
		t.Error("the malicious entry must never be written outside the archive's own directory")
	}
}

func writeRawZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}
