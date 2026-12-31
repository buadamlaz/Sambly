//go:build linux

package files

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func put(t *testing.T, p, content string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func noLeftovers(t *testing.T, dir string) {
	t.Helper()
	left, _ := filepath.Glob(filepath.Join(dir, ".sambly-*"))
	if len(left) > 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

// A directory swapped for a symlink between the check and the use must not
// lead outside the allowed directories, for reading or for writing.
func TestSymlinkSwapNeverEscapes(t *testing.T) {
	root, allowed := setupRoot(t)
	outside := t.TempDir()
	put(t, filepath.Join(outside, "f.txt"), "SECRET")
	real, link, cur := filepath.Join(root, "real"), filepath.Join(root, "link"), filepath.Join(root, "cur")
	os.Mkdir(real, 0755)
	put(t, filepath.Join(real, "f.txt"), "public")
	os.Symlink(outside, link)
	os.Rename(real, cur)

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			os.Rename(cur, real)
			os.Rename(link, cur)
			os.Rename(cur, link)
			os.Rename(real, cur)
		}
	}()
	target := filepath.Join(cur, "f.txt")
	for end := time.Now().Add(700 * time.Millisecond); time.Now().Before(end); {
		if f, _, err := OpenForDownload(target, allowed); err == nil {
			b, _ := io.ReadAll(f)
			f.Close()
			if string(b) == "SECRET" {
				t.Error("read a file outside the allowed directories")
				break
			}
		}
		if tf, err := ReadText(target, allowed); err == nil && tf.Content == "SECRET" {
			t.Error("editor read a file outside the allowed directories")
			break
		}
		WriteText(target, "public", "", allowed)
		WriteUpload(cur, "up.txt", strings.NewReader("x"), true, allowed)
		SetPermissions(target, "0600", "", allowed)
	}
	close(stop)
	<-done
	if got := get(t, filepath.Join(outside, "f.txt")); got != "SECRET" {
		t.Errorf("a file outside was overwritten: %q", got)
	}
	if info, _ := os.Stat(filepath.Join(outside, "f.txt")); info.Mode().Perm() != 0644 {
		t.Errorf("a file outside had its mode changed: %v", info.Mode())
	}
	if _, err := os.Stat(filepath.Join(outside, "up.txt")); err == nil {
		t.Error("an upload landed outside")
	}
}

func TestNamedPipeIsRefusedNotWaitedFor(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "d", "pipe")
	os.Mkdir(filepath.Dir(p), 0755)
	if err := syscall.Mkfifo(p, 0644); err != nil {
		t.Skip(err)
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if _, _, err := OpenForDownload(p, allowed); err != ErrNotRegular {
			t.Errorf("download: %v", err)
		}
		if _, err := ReadText(p, allowed); err != ErrNotRegular {
			t.Errorf("edit: %v", err)
		}
		if err := Copy(filepath.Dir(p), root, "copy", allowed); err != ErrNotRegular {
			t.Errorf("copy: %v", err)
		}
		if err := Compress([]string{filepath.Dir(p)}, root, "a.zip", allowed); err != ErrNotRegular {
			t.Errorf("compress: %v", err)
		}
		if err := SetPermissions(filepath.Dir(p), "0750", "", allowed); err != nil {
			t.Errorf("a pipe inside must not stop a recursive permission change: %v", err)
		}
		if err := Delete(p, allowed); err != nil {
			t.Errorf("delete: %v", err)
		}
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("blocked on a named pipe")
	}
	for _, n := range []string{"copy", "a.zip"} {
		if _, err := os.Lstat(filepath.Join(root, n)); err == nil {
			t.Errorf("%s left behind after a failure", n)
		}
	}
}

type brokenReader struct{ n int }

func (b *brokenReader) Read(p []byte) (int, error) {
	if b.n == 0 {
		return 0, syscall.ENOSPC
	}
	b.n--
	return copy(p, "partial"), nil
}

func TestFailedOverwriteKeepsTheOldFile(t *testing.T) {
	root, allowed := setupRoot(t)
	put(t, filepath.Join(root, "a.txt"), "original")
	err := WriteUpload(root, "a.txt", &brokenReader{3}, true, allowed)
	if !IsDiskFull(err) {
		t.Errorf("expected the write error back, got %v", err)
	}
	if got := get(t, filepath.Join(root, "a.txt")); got != "original" {
		t.Errorf("original lost: %q", got)
	}
	if WriteUpload(root, "new.txt", &brokenReader{3}, false, allowed) == nil {
		t.Error("expected an error")
	}
	if _, err := os.Lstat(filepath.Join(root, "new.txt")); err == nil {
		t.Error("half an upload was left behind")
	}
	noLeftovers(t, root)
}

func TestSaveKeepsModeAndOwner(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "a.sh")
	put(t, p, "old")
	os.Chmod(p, 0750|os.ModeSetgid)
	if os.Getuid() == 0 {
		os.Chown(p, 1234, 2345)
		os.Chmod(p, 0750|os.ModeSetgid)
	}
	before, _ := os.Stat(p)
	if _, err := WriteText(p, "new", "", allowed); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(p)
	// Everything but setgid, which a write to a program always drops.
	if want := before.Mode() &^ os.ModeSetgid; after.Mode() != want {
		t.Errorf("mode %v became %v, want %v", before.Mode(), after.Mode(), want)
	}
	b, a := before.Sys().(*syscall.Stat_t), after.Sys().(*syscall.Stat_t)
	if b.Uid != a.Uid || b.Gid != a.Gid {
		t.Errorf("owner %d:%d became %d:%d", b.Uid, b.Gid, a.Uid, a.Gid)
	}
	noLeftovers(t, root)
}

func TestEditorKeepsEncodingBOMAndLineEndings(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "a.txt")
	for name, c := range map[string]struct{ disk, seen, edited, want string }{
		"windows-1254": {"\xde\xeefa \xfd\xf0\xfc", "Şîfa ığü", "Şîfa ığü İ", "\xde\xeefa \xfd\xf0\xfc \xdd"},
		"utf-8":        {"ığü", "ığü", "ığüş", "ığüş"},
		"bom":          {"\xef\xbb\xbfx", "x", "xy", "\xef\xbb\xbfxy"},
		"crlf":         {"a\r\nb\r\n", "a\r\nb\r\n", "a\nb\nc\n", "a\r\nb\r\nc\r\n"},
		"lf":           {"a\nb\n", "a\nb\n", "a\n", "a\n"},
	} {
		put(t, p, c.disk)
		tf, err := ReadText(p, allowed)
		if err != nil || tf.Content != c.seen {
			t.Errorf("%s: read %q, %v", name, tf.Content, err)
		}
		if _, err := WriteText(p, c.edited, tf.Hash, allowed); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := get(t, p); got != c.want {
			t.Errorf("%s: wrote %q, want %q", name, got, c.want)
		}
	}
	put(t, p, "\xfe")
	if _, err := WriteText(p, "日本", "", allowed); err != ErrEncoding {
		t.Errorf("expected ErrEncoding, got %v", err)
	}
	var all []byte
	for i := 1; i < 256; i++ {
		all = append(all, byte(i))
	}
	if back, ok := encodeWin1254(decode8bit(all, &win1254)); !ok || !bytes.Equal(back, all) {
		t.Error("windows-1254 does not round-trip")
	}
}

func TestEditorRefusesAStaleSave(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "a.txt")
	put(t, p, "one")
	tf, _ := ReadText(p, allowed)
	put(t, p, "someone else's")
	if _, err := WriteText(p, "mine", tf.Hash, allowed); err != ErrChanged {
		t.Errorf("expected ErrChanged, got %v", err)
	}
	if get(t, p) != "someone else's" {
		t.Error("overwritten anyway")
	}
	tf, _ = ReadText(p, allowed)
	hash, err := WriteText(p, "mine", tf.Hash, allowed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteText(p, "mine 2", hash, allowed); err != nil {
		t.Errorf("the returned hash must allow the next save: %v", err)
	}
}

func TestNonUTF8NamesAreManageable(t *testing.T) {
	root, allowed := setupRoot(t)
	put(t, filepath.Join(root, "\xfe\xfdk.txt"), "x")
	list, err := List(root, allowed)
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	shown := EncodeName(list[0].Name)
	if shown == list[0].Name || DecodeName(shown) != list[0].Name {
		t.Fatalf("%q does not round-trip", shown)
	}
	if err := Rename(filepath.Join(root, shown), "şık.txt", allowed); err != nil {
		t.Fatal(err)
	}
	if get(t, filepath.Join(root, "şık.txt")) != "x" {
		t.Error("not renamed")
	}
}

type ze struct {
	name, body string
	flags      uint16
}

func makeZip(t *testing.T, p string, entries ...ze) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Deflate, Flags: e.flags})
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, e.body)
	}
	zw.Close()
	put(t, p, buf.String())
}

func TestExtractRejectsBadArchivesCleanly(t *testing.T) {
	root, allowed := setupRoot(t)
	p := filepath.Join(root, "a.zip")
	for name, c := range map[string]struct {
		entries []ze
		want    error
	}{
		"slip":      {[]ze{{"ok.txt", "x", 0}, {"../x", "x", 0}}, ErrArchiveUnsafe},
		"inner":     {[]ze{{"d/../../x", "x", 0}}, ErrArchiveUnsafe},
		"absolute":  {[]ze{{"/etc/x", "x", 0}}, ErrArchiveUnsafe},
		"duplicate": {[]ze{{"a", "1", 0}, {"a", "2", 0}}, ErrArchiveBad},
		"file+dir":  {[]ze{{"a", "1", 0}, {"a/b", "2", 0}}, ErrArchiveBad},
		"encrypted": {[]ze{{"a", "1", 1}}, ErrArchiveEncrypted},
		"nul":       {[]ze{{"a\x00b", "1", 0}}, ErrInvalidName},
		"long":      {[]ze{{strings.Repeat("a", 300), "1", 0}}, ErrInvalidName},
	} {
		makeZip(t, p, c.entries...)
		if _, err := Extract(p, nil, allowed); err != c.want {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
		if left, _ := os.ReadDir(root); len(left) != 1 {
			t.Errorf("%s: left something behind: %v", name, left)
		}
	}

	// One flipped byte in the compressed data.
	makeZip(t, p, ze{"good", "g", 0}, ze{"bad", strings.Repeat("hello ", 100), 0})
	raw := []byte(get(t, p))
	raw[bytes.Index(raw, []byte("bad"))+8] ^= 0xff
	put(t, p, string(raw))
	if _, err := Extract(p, nil, allowed); err != ErrArchiveBad {
		t.Errorf("damaged: got %v", err)
	}
	if left, _ := os.ReadDir(root); len(left) != 1 {
		t.Errorf("damaged: left something behind: %v", left)
	}

	makeZip(t, p, ze{`win\sub\x.txt`, "x", 0}, ze{"win/sub/", "", 0})
	if _, err := Extract(p, nil, allowed); err != nil {
		t.Fatal(err)
	}
	if get(t, filepath.Join(root, "win/sub/x.txt")) != "x" {
		t.Error("backslash names must become folders")
	}
}

func TestExtractChecksTheClaimedSizeFirst(t *testing.T) {
	zr := &zip.Reader{File: []*zip.File{{FileHeader: zip.FileHeader{Name: "a", UncompressedSize64: 600}}, {FileHeader: zip.FileHeader{Name: "b", UncompressedSize64: 600}}}}
	if _, err := checkArchive(zr, 1000, true); err != ErrArchiveTooBig {
		t.Errorf("got %v", err)
	}
	if _, err := checkArchive(zr, 2000, true); err != nil {
		t.Errorf("got %v", err)
	}
	if _, err := checkArchive(&zip.Reader{File: make([]*zip.File, maxArchiveEntries+1)}, 1<<40, true); err != ErrArchiveTooBig {
		t.Errorf("got %v", err)
	}
}

func TestCrossDeviceCopyKeepsMetadata(t *testing.T) {
	root, allowed := setupRoot(t)
	src := filepath.Join(root, "s")
	os.Mkdir(src, 0755)
	put(t, filepath.Join(src, "f"), "x")
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if os.Getuid() == 0 {
		os.Chown(filepath.Join(src, "f"), 1234, 2345)
	}
	os.Chtimes(filepath.Join(src, "f"), old, old)
	os.Chtimes(src, old, old)
	r, _, err := beneath(root, allowed)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := copyTree(r, "s", r, "d", true); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"d", "d/f"} {
		info, err := os.Stat(filepath.Join(root, n))
		if err != nil || !info.ModTime().Equal(old) {
			t.Errorf("%s: time not kept: %v %v", n, info.ModTime(), err)
		}
	}
	a, _ := os.Stat(filepath.Join(src, "f"))
	b, _ := os.Stat(filepath.Join(root, "d/f"))
	if a.Sys().(*syscall.Stat_t).Uid != b.Sys().(*syscall.Stat_t).Uid {
		t.Error("owner not kept")
	}
	if err := Move(src, filepath.Join(root, "d"), allowed); err != nil {
		t.Fatal(err)
	}
	if err := Move(filepath.Join(root, "d"), filepath.Join(root, "d", "s"), allowed); !errors.Is(err, ErrIntoSelf) {
		t.Errorf("moving a folder into itself: %v", err)
	}
}

func TestZipDirectoryIsMeasuredBeforeReadingIt(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := range 1000 {
		zw.Create(fmt.Sprintf("file-%04d", i))
	}
	zw.SetComment("PK\x05 not the end")
	zw.Close()
	// 46 bytes and a 9 byte name per entry, a little more with extras.
	if n := zipDirectorySize(bytes.NewReader(buf.Bytes()), int64(buf.Len())); n < 55_000 || n > 90_000 {
		t.Errorf("directory of 1000 entries measured as %d bytes", n)
	}
	// A directory that claims to be empty is measured all the same.
	raw := buf.Bytes()
	i := bytes.LastIndex(raw, []byte("PK\x05\x06"))
	copy(raw[i+12:], []byte{0, 0, 0, 0})
	if n := zipDirectorySize(bytes.NewReader(raw), int64(len(raw))); n < 55_000 {
		t.Errorf("lying record believed: %d", n)
	}
	if n := zipDirectorySize(bytes.NewReader([]byte("no")), 2); n != 0 {
		t.Errorf("not a zip: %d", n)
	}
}

func TestAnAllowedRootInsideAnotherStaysPut(t *testing.T) {
	root, _ := setupRoot(t)
	inner := filepath.Join(root, "inner")
	os.Mkdir(inner, 0755)
	allowed := []string{root, inner}
	if err := Rename(inner, "x", allowed); err != ErrNotAllowed {
		t.Errorf("rename: %v", err)
	}
	if err := Delete(inner, allowed); err != ErrNotAllowed {
		t.Errorf("delete: %v", err)
	}
}

// "/" as an allowed directory opens everything beneath it, but is never
// itself deleted, renamed, copied, packed or given new permissions.
func TestWholeDisk(t *testing.T) {
	dir, all := t.TempDir(), []string{"/"}
	if _, err := List("/", all); err != nil {
		t.Fatal(err)
	}
	if err := Mkdir(dir, "a", all); err != nil {
		t.Fatal(err)
	}
	if err := WriteUpload(filepath.Join(dir, "a"), "f", strings.NewReader("x"), false, all); err != nil {
		t.Fatal(err)
	}
	if err := Copy(filepath.Join(dir, "a"), dir, "b", all); err != nil {
		t.Fatal(err)
	}
	if err := Delete(filepath.Join(dir, "a"), all); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"delete": Delete("/", all), "rename": Rename("/", "x", all), "move": Move("/", dir, all),
		"copy": Copy("/", dir, "x", all), "zip": Compress([]string{"/"}, dir, "x.zip", all),
		"mode": SetPermissions("/", "0700", "", all),
	} {
		if err == nil {
			t.Errorf("%s of / was not refused", name)
		}
	}
	if _, err := os.Stat("/proc/self"); err == nil {
		if err := Copy("/proc/sys/kernel", dir, "p", all); err != ErrNotRegular {
			t.Errorf("copying /proc: %v", err)
		}
		if err := Compress([]string{"/proc/sys/kernel"}, dir, "p.zip", all); err != ErrNotRegular {
			t.Errorf("packing /proc: %v", err)
		}
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}

func TestOldTemporaryFilesGoAway(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-25 * time.Hour)
	for name, stale := range map[string]bool{".sambly-0123456789abcdef.tmp": true, ".sambly-1123456789abcdef.tmp": false, ".sambly-notes.tmp": true} {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte("x"), 0o600)
		if stale {
			os.Chtimes(p, old, old)
		}
	}
	list, err := List(dir, []string{dir})
	if err != nil || len(list) != 1 || list[0].Name != ".sambly-notes.tmp" {
		t.Errorf("%v %v", list, err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 2 {
		t.Errorf("%v", left)
	}
}
