package files

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strconv"
	"time"
	"unicode/utf8"
)

// Text editing (docs/modules/files.md §5): a file can be opened in the browser and saved back. The limits are
// deliberately small — this is a quick fix for a note or a config file, not a code editor over the network.

// MaxEditBytes bounds one read or write through the editor.
const MaxEditBytes = 4 << 20

// ErrStale is returned when a save would overwrite a file that changed since it was read (the ETag differs).
var ErrStale = errors.New("files: the file changed since it was opened")

// TextFile is one file handed to the viewer/editor: its text (when it is text), plus what the UI needs to decide
// between editing it, previewing it and offering a download.
type TextFile struct {
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	Content    string    `json:"content"`
	Size       int64     `json:"size"`
	MIME       string    `json:"mime"`
	ETag       string    `json:"etag"`
	Binary     bool      `json:"binary"`
	Truncated  bool      `json:"truncated"`
	Writable   bool      `json:"writable"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

// ETag is the version token of a file: size and modification time, enough to detect an outside change between the
// read and the save (and identical to the ETag the download route sends, so the browser and the editor agree).
func ETag(size int64, mod time.Time) string {
	return `"` + strconv.FormatInt(size, 10) + "-" + strconv.FormatInt(mod.UnixMilli(), 10) + `"`
}

// ReadText opens p for the viewer. Binary files answer with no content (the UI shows a download instead) and a file
// larger than MaxEditBytes is truncated, which the UI must not let the user save.
func (s *Service) ReadText(ctx context.Context, acc Access, rootID, p string) (TextFile, error) {
	if sess, err := s.session(ctx, acc); err != nil {
		return TextFile{}, err
	} else if sess != nil {
		return s.readTextWorker(ctx, sess, acc, rootID, p)
	}
	or, clean, root, level, err := s.open(acc, rootID, p, LevelRead)
	if err != nil {
		return TextFile{}, err
	}
	defer or.Close()
	if clean == "." {
		return TextFile{}, ErrIsDir
	}
	info, err := or.Lstat(clean)
	if err != nil {
		return TextFile{}, mapErr(err)
	}
	if info.IsDir() {
		return TextFile{}, ErrIsDir
	}
	if !info.Mode().IsRegular() { // a symlink or a device: never render it as if it were a file
		return TextFile{}, ErrInvalidPath
	}
	out := TextFile{Path: clean, Name: path.Base(clean), Size: info.Size(), MIME: mimeOf(clean),
		ETag: ETag(info.Size(), info.ModTime()), ModifiedAt: info.ModTime(),
		Writable: level >= LevelWrite && !root.ReadOnly}
	f, err := or.Open(clean)
	if err != nil {
		return TextFile{}, mapErr(err)
	}
	defer f.Close()
	buf := make([]byte, 0, min(info.Size(), MaxEditBytes)+1)
	buf, err = io.ReadAll(io.LimitReader(f, MaxEditBytes+1))
	if err != nil {
		return TextFile{}, err
	}
	if len(buf) > MaxEditBytes {
		out.Truncated = true
		buf = buf[:MaxEditBytes]
	}
	out.Binary = isBinary(buf)
	if !out.Binary {
		out.Content = string(buf)
	}
	return out, nil
}

// isBinary reports whether content is not plain UTF-8 text: a NUL byte or an invalid sequence is enough. A UTF-8
// BOM is accepted because editors and Windows tools add it.
func isBinary(b []byte) bool {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		b = b[3:]
	}
	for _, c := range b {
		if c == 0 {
			return true
		}
	}
	return !utf8.Valid(b)
}

// WriteText replaces the content of an existing file atomically: a temporary file in the same folder is fsynced and
// renamed over the target, so a crash never leaves half a note. A non-empty etag adds optimistic concurrency: if the
// file changed since it was opened the save is refused with ErrStale instead of quietly losing the other edit.
func (s *Service) WriteText(ctx context.Context, acc Access, rootID, p, content, etag string) (TextFile, error) {
	if sess, err := s.session(ctx, acc); err != nil {
		return TextFile{}, err
	} else if sess != nil {
		return s.writeTextWorker(ctx, sess, acc, rootID, p, content, etag)
	}
	if len(content) > MaxEditBytes {
		return TextFile{}, ErrTooLarge
	}
	or, clean, root, _, err := s.open(acc, rootID, p, LevelWrite)
	if err != nil {
		return TextFile{}, err
	}
	defer or.Close()
	if root.ReadOnly {
		return TextFile{}, ErrReadOnly
	}
	if clean == "." {
		return TextFile{}, ErrInvalidPath
	}
	info, err := or.Lstat(clean)
	if err != nil {
		return TextFile{}, mapErr(err) // the editor saves existing files; a new one goes through upload
	}
	if info.IsDir() {
		return TextFile{}, ErrIsDir
	}
	if !info.Mode().IsRegular() {
		return TextFile{}, ErrInvalidPath
	}
	if etag != "" && etag != ETag(info.Size(), info.ModTime()) {
		return TextFile{}, ErrStale
	}
	tmpName := path.Join(path.Dir(clean), ".yubeos-edit-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	tmp, err := or.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return TextFile{}, mapErr(err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			_ = or.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(content); err != nil {
		return TextFile{}, err
	}
	if err := tmp.Sync(); err != nil {
		return TextFile{}, err
	}
	if err := tmp.Close(); err != nil {
		return TextFile{}, err
	}
	if err := or.Rename(tmpName, clean); err != nil {
		return TextFile{}, mapErr(err)
	}
	ok = true
	return s.ReadText(ctx, acc, rootID, clean)
}

func min(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
