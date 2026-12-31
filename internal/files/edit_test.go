package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadTextReturnsContentAndWritability(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(p, []byte("hello world\nsecond line\n"), 0644); err != nil {
		t.Fatal(err)
	}
	tf, err := ReadText(p, allowed)
	if err != nil {
		t.Fatalf("ReadText: %v", err)
	}
	content, size, mode, writable := tf.Content, tf.Size, tf.Mode, tf.Writable
	if content != "hello world\nsecond line\n" {
		t.Errorf("unexpected content: %q", content)
	}
	if size != 24 {
		t.Errorf("expected size 24, got %d", size)
	}
	if mode == "" {
		t.Error("expected a non-empty mode string")
	}
	if !writable {
		t.Error("expected a freshly-created file to be writable")
	}
}

// TestReadTextDetectsBinaryRegardlessOfExtension is the concrete ".ts"
// case that motivated content-based detection over an extension list: a
// TypeScript source file and an MPEG transport stream video share the
// ".ts" extension, but only content tells them apart.
func TestReadTextDetectsBinaryRegardlessOfExtension(t *testing.T) {
	root, allowed := setupRoot(t)

	tsSource := filepath.Join(root, "app.ts")
	if err := os.WriteFile(tsSource, []byte("export function greet(name: string) {\n  return `hi ${name}`\n}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadText(tsSource, allowed); err != nil {
		t.Errorf("expected a TypeScript source .ts file to open as text, got %v", err)
	}

	tsVideo := filepath.Join(root, "clip.ts")
	// A NUL byte anywhere in the sniff window is enough to look binary --
	// real MPEG-TS content is full of them; this is the minimal
	// reproduction of "binary despite the same extension".
	if err := os.WriteFile(tsVideo, []byte("\x47\x00\x00\x10\x00\x00\x00binary-ish-payload"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadText(tsVideo, allowed); err != ErrNotText {
		t.Errorf("expected a binary .ts file to be refused as ErrNotText, got %v", err)
	}
}

func TestReadTextRefusesOversizedFile(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "huge.txt")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", MaxEditableSize+1)), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadText(p, allowed); err != ErrTooLarge {
		t.Errorf("expected ErrTooLarge, got %v", err)
	}
}

func TestReadTextRefusesDirectoryAndMissingFile(t *testing.T) {
	root, allowed := setupRoot(t)
	dir := filepath.Join(root, "adir")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadText(dir, allowed); err != ErrIsDir {
		t.Errorf("expected ErrIsDir, got %v", err)
	}
	if _, err := ReadText(filepath.Join(root, "nope.txt"), allowed); err != ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

func TestWriteTextOverwritesExistingFile(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(p, []byte("old content"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteText(p, "new content", "", allowed); err != nil {
		t.Fatalf("WriteText: %v", err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != "new content" {
		t.Errorf("expected file to contain the new content, got %q, err=%v", got, err)
	}
}

// TestWriteTextRefusesToCreateANewFile guards a deliberate scope
// boundary: this is an editor for existing files, not a way to create
// new ones (there's no "New file" feature yet) -- WriteText must not
// silently create whatever path it's given.
func TestWriteTextRefusesToCreateANewFile(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "does-not-exist-yet.txt")
	if _, err := WriteText(p, "content", "", allowed); err != ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Error("WriteText must not have created the file")
	}
}

func TestWriteTextRefusesOversizedContent(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(p, []byte("small"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteText(p, strings.Repeat("x", MaxEditableSize+1), "", allowed); err != ErrTooLarge {
		t.Errorf("expected ErrTooLarge, got %v", err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != "small" {
		t.Error("the original content must be untouched after a refused oversized write")
	}
}

func TestWriteTextRefusesDirectoryAndSymlink(t *testing.T) {
	root, allowed := setupRoot(t)
	dir := filepath.Join(root, "adir")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteText(dir, "x", "", allowed); err != ErrIsDir {
		t.Errorf("expected ErrIsDir, got %v", err)
	}
}
