package files

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

var (
	ErrNotZip        = errors.New("files: not a .zip archive")
	ErrArchiveUnsafe = errors.New("files: archive entry escapes the destination folder")
	// ErrArchiveBad: damaged, contradictory (the same entry twice), or
	// using a compression method this program doesn't know.
	ErrArchiveBad       = errors.New("files: archive is damaged or unsupported")
	ErrArchiveEncrypted = errors.New("files: archive is password protected")
	ErrArchiveTooBig    = errors.New("files: archive content does not fit")
)

// maxArchiveEntries stops an archive that is all entries and no content.
const maxArchiveEntries = 200_000

// maxZipDirectory is the same limit before the entries are read into memory:
// 200,000 of them with long names stay below it.
const maxZipDirectory = 64 << 20

// zipDirectorySize returns the size of a zip's list of entries, from the
// record at its end (0 if there is none; zip.NewReader reports that). It is
// measured up to that record, not taken from the size stated there.
func zipDirectorySize(r io.ReaderAt, size int64) int64 {
	const recordLen, maxComment = 22, 1<<16 - 1
	n := min(size, recordLen+maxComment)
	buf := make([]byte, n)
	if _, err := r.ReadAt(buf, size-n); err != nil && err != io.EOF {
		return 0
	}
	i := bytes.LastIndex(buf, []byte("PK\x05\x06"))
	if i < 0 || len(buf)-i < recordLen {
		return 0
	}
	end := size - n + int64(i)
	start := int64(binary.LittleEndian.Uint32(buf[i+16:]))
	stated := int64(binary.LittleEndian.Uint32(buf[i+12:]))
	if i >= 20 && bytes.Equal(buf[i-20:i-16], []byte("PK\x06\x07")) { // zip64
		rec := make([]byte, 56)
		if _, err := r.ReadAt(rec, int64(binary.LittleEndian.Uint64(buf[i-12:]))); err == nil && bytes.HasPrefix(rec, []byte("PK\x06\x06")) {
			stated = int64(binary.LittleEndian.Uint64(rec[40:]))
			start = int64(binary.LittleEndian.Uint64(rec[48:]))
		}
	}
	return max(stated, end-start)
}

// Compress creates a new .zip archive named name inside dir, containing
// each of paths as a top-level entry -- a directory is added recursively
// under its own base name, exactly like Copy, refusing to read through a
// symlink anywhere in the tree.
func Compress(paths []string, dir, name string, allowedDirs []string) error {
	if len(paths) == 0 {
		return ErrInvalidName
	}
	// dir's own authorization/existence check runs before name's mere
	// well-formedness, for the same reason as Mkdir/Touch/Copy.
	cleanDir, err := resolveDir(dir, allowedDirs)
	if err != nil {
		return err
	}
	if !validLeafName(DecodeName(name)) || !strings.EqualFold(filepath.Ext(name), ".zip") {
		return ErrInvalidName
	}
	dstRoot, dst, err := newChild(cleanDir, name, allowedDirs)
	if err != nil {
		return err
	}
	defer dstRoot.Close()

	sources := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		clean, info, err := resolveEntry(p, allowedDirs)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrIsSymlink
		}
		if filepath.Dir(clean) == clean {
			return ErrNotAllowed // "/" itself
		}
		if seen[filepath.Base(clean)] {
			return ErrExists // two entries of one name can't be unpacked again
		}
		seen[filepath.Base(clean)] = true
		sources = append(sources, clean)
	}

	out, err := dstRoot.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return existsErr(err)
	}
	err = writeZip(out, sources, allowedDirs)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = shareIn(dstRoot, dst)
	}
	if err != nil {
		dstRoot.Remove(dst)
	}
	return err
}

func writeZip(out *os.File, sources []string, allowedDirs []string) error {
	self, err := out.Stat()
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)
	for _, src := range sources {
		root, rel, err := beneath(src, allowedDirs)
		if err != nil {
			return err
		}
		err = addToZip(zw, root, rel, filepath.Base(src), self)
		root.Close()
		if err != nil {
			return err
		}
	}
	return zw.Close()
}

// zipName is name as Unicode: zip readers expect UTF-8.
func zipName(name string) string {
	if utf8.ValidString(name) {
		return name
	}
	return decode8bit([]byte(name), &win1254)
}

func addToZip(zw *zip.Writer, root *os.Root, rel, arcName string, self os.FileInfo) error {
	f, info, err := openChecked(root, rel, os.O_RDONLY)
	if err != nil {
		return err
	}
	defer f.Close()
	if os.SameFile(info, self) {
		return nil // the archive being written, inside a folder it contains
	}
	if isKernelFS(f) {
		return ErrNotRegular
	}
	fh, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	fh.Name = zipName(arcName)
	if info.IsDir() {
		entries, err := f.ReadDir(-1)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			fh.Name += "/"
			_, err := zw.CreateHeader(fh)
			return err
		}
		for _, e := range entries {
			if err := addToZip(zw, root, filepath.Join(rel, e.Name()), arcName+"/"+e.Name(), self); err != nil {
				return err
			}
		}
		return nil
	}
	fh.Method = zip.Deflate
	w, err := zw.CreateHeader(fh)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

// zipEntry is one archive entry with its name decoded and checked.
type zipEntry struct {
	file *zip.File
	name string // relative, slash-separated, clean
}

// checkArchive decides everything that can be decided before a single byte
// is written: unsafe names, encryption, duplicates and the total size.
func checkArchive(zr *zip.Reader, free uint64, haveFree bool) ([]zipEntry, error) {
	if len(zr.File) > maxArchiveEntries {
		return nil, ErrArchiveTooBig
	}
	entries := make([]zipEntry, 0, len(zr.File))
	isFile := map[string]bool{}
	var total uint64
	for _, f := range zr.File {
		name := f.Name
		if !utf8.ValidString(name) {
			// Older Windows zip tools store the DOS code page, not UTF-8.
			name = decode8bit([]byte(name), &cp857)
		}
		name = strings.ReplaceAll(name, `\`, "/")
		if strings.HasPrefix(name, "/") {
			return nil, ErrArchiveUnsafe
		}
		for _, seg := range strings.Split(name, "/") {
			if seg == ".." {
				return nil, ErrArchiveUnsafe
			}
			if len(seg) > maxNameBytes {
				return nil, ErrInvalidName
			}
		}
		name = path.Clean(name)
		if name == "." {
			continue
		}
		if strings.IndexByte(name, 0) >= 0 || len(name) > 3500 {
			return nil, ErrInvalidName
		}
		if f.Mode()&os.ModeSymlink != 0 {
			continue // never recreated, see Extract
		}
		if f.Flags&0x1 != 0 {
			return nil, ErrArchiveEncrypted
		}
		dir := f.FileInfo().IsDir()
		if was, dup := isFile[name]; dup && (was || !dir) {
			return nil, ErrArchiveBad
		}
		isFile[name] = !dir
		if total += f.UncompressedSize64; total < f.UncompressedSize64 {
			return nil, ErrArchiveTooBig
		}
		entries = append(entries, zipEntry{f, name})
	}
	// Leave the disk some room: a full one breaks everything else on the
	// server. Sizes are what the archive claims; unpacking holds it to that.
	if haveFree && total > free/100*95 {
		return nil, ErrArchiveTooBig
	}
	return entries, nil
}

// Extract unpacks the .zip archive at path directly into its own directory
// ("extract here", matching the file browser's menu label exactly -- it
// never invents an extra wrapper folder around the archive's own content,
// since Compress already puts each compressed item under its own
// top-level name, and double-wrapping that would nest a folder inside a
// second copy of itself). An entry whose name would leave that directory
// (a "zip slip") rejects the whole archive, and an entry that would itself
// be a symlink is skipped rather than recreated, since a later entry
// writing "through" it could otherwise escape.
//
// The whole operation is all-or-nothing: everything is unpacked into a
// hidden temporary folder first and moved into place only once complete.
//
// renames maps an archive's own top-level entry name to a different name
// to write it under instead -- how a caller resolves a collision with
// something already in the destination directory (see Copy's own,
// simpler override-name parameter for the equivalent single-item case).
// A collision with no entry in renames is reported back via the returned
// conflicts slice rather than failing outright, so a caller can offer the
// same auto-suffixed "(copy)"/"(copy 2)" retry the file browser's own
// Paste already does for Copy, instead of a dead-end error -- nothing is
// written while conflicts is non-empty. Pass a nil map on a caller's
// first attempt.
func Extract(archive string, renames map[string]string, allowedDirs []string) (conflicts []string, err error) {
	clean, info, err := resolveEntry(archive, allowedDirs)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrIsSymlink
	}
	if info.IsDir() {
		return nil, ErrIsDir
	}
	if !strings.EqualFold(filepath.Ext(clean), ".zip") {
		return nil, ErrNotZip
	}
	root, rel, err := beneath(clean, allowedDirs)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	destDir := filepath.Dir(rel)

	f, info, err := openRegular(root, rel, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if zipDirectorySize(f, info.Size()) > maxZipDirectory {
		return nil, ErrArchiveTooBig
	}
	zr, err := zip.NewReader(f, info.Size())
	if err != nil {
		return nil, ErrNotZip
	}
	free, haveFree := freeBytes(f)
	entries, err := checkArchive(zr, free, haveFree)
	if err != nil {
		return nil, err
	}

	target := map[string]string{} // top-level name in the archive -> name on disk
	taken := map[string]bool{}
	for _, e := range entries {
		top, _, _ := strings.Cut(e.name, "/")
		if _, done := target[top]; done {
			continue
		}
		write := top
		if renamed, ok := renames[top]; ok {
			write = DecodeName(renamed)
		}
		if !validLeafName(write) {
			return nil, ErrInvalidName
		}
		target[top] = write
		if _, err := root.Lstat(filepath.Join(destDir, write)); err == nil || taken[write] {
			conflicts = append(conflicts, top)
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		taken[write] = true
	}
	if len(conflicts) > 0 {
		return conflicts, nil
	}

	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return nil, err
	}
	tmp := filepath.Join(destDir, ".sambly-"+hex.EncodeToString(suffix)+".tmp")
	if err := root.Mkdir(tmp, 0755); err != nil {
		return nil, err
	}
	defer root.RemoveAll(tmp)
	for _, e := range entries {
		if err := extractOne(root, tmp, e); err != nil {
			return nil, err
		}
	}

	var placed []string
	for top, write := range target {
		dst := filepath.Join(destDir, write)
		if err := moveEntry(root, filepath.Join(tmp, top), root, dst); err != nil {
			for _, p := range placed {
				root.RemoveAll(p)
			}
			return nil, err
		}
		placed = append(placed, dst)
		if err := shareIn(root, dst); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

func extractOne(root *os.Root, dest string, e zipEntry) error {
	target := filepath.Join(dest, filepath.FromSlash(e.name))
	if e.file.FileInfo().IsDir() {
		return archiveErr(root.MkdirAll(target, 0755))
	}
	if err := root.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return archiveErr(err)
	}
	rc, err := e.file.Open()
	if err != nil {
		return archiveErr(err)
	}
	defer rc.Close()
	out, err := root.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return archiveErr(err)
	}
	defer out.Close()
	want := int64(e.file.UncompressedSize64)
	n, err := io.Copy(out, io.LimitReader(rc, want+1))
	if err != nil {
		return archiveErr(err)
	}
	if n != want {
		return ErrArchiveBad
	}
	return out.Close()
}

// archiveErr separates the archive's own faults from the disk's.
func archiveErr(err error) error {
	if err == nil || IsDiskFull(err) {
		return err
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) && !os.IsExist(err) && !errors.Is(err, errNotDirSys) {
		return err
	}
	return ErrArchiveBad
}
