package files

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	ErrNotText  = errors.New("files: not a text file")
	ErrTooLarge = errors.New("files: file too large to edit")
	// ErrChanged: the file is no longer what the editor loaded.
	ErrChanged = errors.New("files: changed since it was opened")
	// ErrEncoding: the text holds a character the file's own (non-UTF-8)
	// encoding cannot store.
	ErrEncoding = errors.New("files: text cannot be stored in the file's encoding")
)

const (
	// MaxEditableSize caps what the browser's text editor will open --
	// unrelated to filesystem.max_upload_mb, since editing needs the
	// whole file in browser memory plus a textarea/CodeMirror instance,
	// not a streamed write to disk.
	MaxEditableSize = 5 * 1024 * 1024 // 5MB
	// sniffWindow is how much of a file looksBinary checks -- the same
	// window size git itself uses to decide "is this a text file".
	sniffWindow = 8000
)

// looksBinary reports whether data appears to be binary rather than text:
// a NUL byte anywhere in the first sniffWindow bytes, which no real text
// file produces. This is deliberately extension-agnostic -- a ".ts"
// TypeScript source file and a ".ts" MPEG transport stream video share an
// extension, but only a content check tells them apart.
func looksBinary(data []byte) bool {
	n := len(data)
	if n > sniffWindow {
		n = sniffWindow
	}
	return bytes.IndexByte(data[:n], 0) != -1
}

// TextFile is a file as the text editor sees it.
type TextFile struct {
	Content  string // always UTF-8, without a byte order mark
	Size     int64
	Mode     string
	Writable bool
	Encoding string // EncodingUTF8 or EncodingWin
	Hash     string // of the bytes on disk; WriteText wants it back
}

var utf8BOM = []byte("\xef\xbb\xbf")

// textFormat is everything about a file's bytes that an editor working on
// plain LF-separated Unicode would lose, and that a save must put back.
type textFormat struct {
	bom, crlf bool
	encoding  string
}

func formatOf(data []byte) textFormat {
	f := textFormat{encoding: EncodingUTF8, bom: bytes.HasPrefix(data, utf8BOM)}
	if !utf8.Valid(data) {
		f.encoding = EncodingWin
	}
	crlf := bytes.Count(data, []byte("\r\n"))
	f.crlf = crlf > 0 && crlf*2 > bytes.Count(data, []byte("\n"))
	return f
}

func (f textFormat) decode(data []byte) string {
	if f.encoding == EncodingWin {
		return decode8bit(data, &win1254)
	}
	return string(bytes.TrimPrefix(data, utf8BOM))
}

func (f textFormat) encode(text string) ([]byte, error) {
	if f.crlf {
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
	}
	if f.encoding == EncodingWin {
		out, ok := encodeWin1254(text)
		if !ok {
			return nil, ErrEncoding
		}
		return out, nil
	}
	if f.bom {
		return append(append([]byte{}, utf8BOM...), text...), nil
	}
	return []byte(text), nil
}

func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readLimited(root *os.Root, rel string) ([]byte, os.FileInfo, error) {
	f, info, err := openRegular(root, rel, os.O_RDONLY)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if info.Size() > MaxEditableSize {
		return nil, nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxEditableSize+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > MaxEditableSize {
		return nil, nil, ErrTooLarge
	}
	return data, info, nil
}

// ReadText loads path's content for the file browser's text editor,
// refusing a directory, a symlink, a file over MaxEditableSize, or one
// whose content looks binary. Writable reports whether the current
// process could actually open the file for writing -- probed directly
// rather than assumed, so the editor can disable Save up front instead of
// letting a write attempt fail confusingly later (e.g. a root-owned
// config file Sambly can read but not modify).
func ReadText(path string, allowedDirs []string) (TextFile, error) {
	clean, _, err := resolveEntry(path, allowedDirs)
	if err != nil {
		return TextFile{}, err
	}
	root, rel, err := beneath(clean, allowedDirs)
	if err != nil {
		return TextFile{}, err
	}
	defer root.Close()
	data, info, err := readLimited(root, rel)
	if err != nil {
		return TextFile{}, err
	}
	if looksBinary(data) {
		return TextFile{}, ErrNotText
	}
	format := formatOf(data)
	out := TextFile{
		Content: format.decode(data), Size: int64(len(data)), Mode: modeString(info),
		Encoding: format.encoding, Hash: contentHash(data),
	}
	if f, _, err := openRegular(root, rel, os.O_WRONLY); err == nil {
		f.Close()
		out.Writable = true
	}
	return out, nil
}

var writeTextMu sync.Mutex

// WriteText replaces an existing text file's content, keeping its
// encoding, byte order mark and line endings, and returns the new
// content's hash. This is an editor, not a way to create new files: the
// target must already exist, and must be neither a directory nor a
// symlink. A non-empty baseHash must match the file as it is now, or
// nothing is written and ErrChanged is returned.
//
// One save at a time: between comparing the hash and replacing the file
// nobody else's save may come.
func WriteText(path string, content string, baseHash string, allowedDirs []string) (string, error) {
	writeTextMu.Lock()
	defer writeTextMu.Unlock()
	// path's own authorization/existence check runs before content's mere
	// size, so probing a disallowed/nonexistent path with an oversized
	// body can't mask what resolveEntry would have said about path itself.
	clean, _, err := resolveEntry(path, allowedDirs)
	if err != nil {
		return "", err
	}
	root, rel, err := beneath(clean, allowedDirs)
	if err != nil {
		return "", err
	}
	defer root.Close()
	current, _, err := readLimited(root, rel)
	if err != nil {
		return "", err
	}
	if baseHash != "" && baseHash != contentHash(current) {
		return "", ErrChanged
	}
	data, err := formatOf(current).encode(content)
	if err != nil {
		return "", err
	}
	if len(data) > MaxEditableSize {
		return "", ErrTooLarge
	}
	if err := writeAtomic(root, rel, bytes.NewReader(data), true); err != nil {
		return "", err
	}
	return contentHash(data), nil
}
