package files

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/fsworker"
)

// This file is ADR-0015 stage 3: when a per-user file worker is available, the operations run as the caller's Linux
// account instead of the daemon's. The daemon keeps the policy decisions it already made (which roots the caller may
// see, which level it has where, which roots are read-only) and the kernel makes the final call: every worker path is
// resolved inside an os.Root opened for that root, with that account's permissions.
//
// Because the writing side moved here, the packaged units list files.roots in ReadWritePaths= of yubeos-priv.service
// (the process that runs the worker), not of yubeosd.service: the daemon only reads inside a root, which
// ProtectSystem=strict still allows. `yubeosctl dropin` renders that drop-in; see docs/modules/files.md §6.
//
// Every call carries the caller's context: a browser that closes a download or a request that hits the server's
// deadline cancels the worker call instead of leaving the goroutine waiting for its own timeout.

// Session is the part of a per-user file worker this package uses. *fsworker.Session implements it; tests use a fake.
// A session is shared by the factory and must not be closed by the caller.
type Session interface {
	List(ctx context.Context, root, rel string, limit int, after, sortBy string) ([]fsworker.Entry, string, error)
	Stat(ctx context.Context, root, rel string) (fsworker.Entry, error)
	OpenRead(ctx context.Context, root, rel string) (*os.File, fsworker.Entry, error)
	OpenWrite(ctx context.Context, root, rel string, create bool) (*os.File, fsworker.Entry, error)
	Create(ctx context.Context, root, rel string, overwrite bool) (*os.File, error)
	Mkdir(ctx context.Context, root, rel string) error
	Rename(ctx context.Context, root, rel, target string) error
	Remove(ctx context.Context, root, rel string, recursive bool) error
}

// Factory opens (or returns the cached) worker session for one Linux account. The daemon owns the session's lifetime.
type Factory interface {
	Open(ctx context.Context, user string) (Session, error)
}

// WithWorker routes every operation through a worker running as the caller's account (nil keeps the daemon's own).
func (s *Service) WithWorker(f Factory) *Service {
	s.worker = f
	return s
}

// workerTimeout bounds one worker call. A worker is a local process and answers in milliseconds; the bound exists so
// a wedged worker cannot hold an HTTP request forever. The caller's own deadline still wins when it is shorter.
const workerTimeout = 30 * time.Second

// workerCtx derives the context of one worker call from the request's. A nil context (an internal caller, a test) is
// read as "no caller deadline".
func workerCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithTimeout(ctx, workerTimeout)
}

// session returns the worker for acc, or nil when this request stays in the daemon: --demo, an API token without a
// Linux account, or a daemon started without the helper.
func (s *Service) session(ctx context.Context, acc Access) (Session, error) {
	if s.worker == nil {
		return nil, nil
	}
	user := acc.linuxName()
	if user == "" {
		return nil, nil
	}
	wctx, cancel := workerCtx(ctx)
	defer cancel()
	return s.worker.Open(wctx, user)
}

// policy is the daemon-side half of an operation: which root, which cleaned path, which level. It never opens the
// root, so it is usable before the work is handed to the worker.
func (s *Service) policy(acc Access, rootID, rel string, need Level) (string, rootEntry, Level, error) {
	r, err := s.root(acc, rootID)
	if err != nil {
		return "", rootEntry{}, LevelNone, err
	}
	clean, err := CleanPath(rel)
	if err != nil {
		return "", rootEntry{}, LevelNone, err
	}
	level, visible := s.levelsAt(acc, r, cleanRel(clean))
	if visible < LevelView {
		return "", rootEntry{}, LevelNone, ErrNotFound
	}
	if level < need {
		if need >= LevelWrite {
			return "", rootEntry{}, level, ErrAccessDenied
		}
		return "", rootEntry{}, level, ErrNotFound
	}
	return clean, r, level, nil
}

// workerErr turns a worker refusal into the error the API already knows.
func workerErr(err error) error {
	var ferr *fsworker.Error
	if !errors.As(err, &ferr) {
		return err
	}
	switch ferr.Code {
	case "not-found":
		return ErrNotFound
	case "exists":
		return ErrExists
	case "denied":
		return ErrAccessDenied
	case "invalid":
		return ErrInvalidPath
	}
	return err
}

func entryOf(e fsworker.Entry) Entry {
	out := Entry{Name: e.Name, Path: e.Path, Dir: e.Dir, Link: e.Link, Size: e.Size, Mode: e.Mode, ModifiedAt: e.ModifiedAt}
	if !out.Dir && !out.Link {
		out.MIME = mimeOf(out.Name)
	}
	return out
}

// editableOf is the rule the local editor path applies: only a regular file is opened as text. A symlink is never
// followed, and a device or a FIFO is never rendered as if it were a file. The worker answers with the lstat view, so
// the two paths agree instead of one of them quietly following a link.
func editableOf(e fsworker.Entry) error {
	switch {
	case e.Dir:
		return ErrIsDir
	case e.Link, !e.Regular:
		return ErrInvalidPath
	}
	return nil
}

// relOf is the worker's form of a cleaned path: "." (the root itself) is "".
func relOf(clean string) string {
	if clean == "." {
		return ""
	}
	return clean
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func (s *Service) listWorker(ctx context.Context, sess Session, acc Access, rootID, dir string, limit int, after, sortBy string) (ListResult, error) {
	clean, r, _, err := s.policy(acc, rootID, dir, LevelNone)
	if err != nil {
		return ListResult{}, err
	}
	wctx, cancel := workerCtx(ctx)
	rows, next, err := sess.List(wctx, r.Path, relOf(clean), limit, after, sortBy)
	cancel()
	if err != nil {
		return ListResult{}, workerErr(err)
	}
	entries := make([]Entry, 0, len(rows))
	for _, row := range rows {
		// The access model is the daemon's: a folder the caller may not see is dropped here, exactly as locally.
		if _, visible := s.levelsAt(acc, r, joinRel(cleanRel(clean), row.Name)); visible < LevelView {
			continue
		}
		entries = append(entries, entryOf(row))
	}
	root := s.rootView(acc, r)
	res := ListResult{Root: root, Path: clean, Entries: entries, Next: next}
	if len(entries) == 0 && next != "" {
		res.Next = next // a page can be empty once the hidden folders are removed; the cursor still moves on
	}
	return res, nil
}

func (s *Service) statWorker(ctx context.Context, sess Session, acc Access, rootID, p string) (Entry, error) {
	clean, r, _, err := s.policy(acc, rootID, p, LevelRead)
	if err != nil {
		return Entry{}, err
	}
	wctx, cancel := workerCtx(ctx)
	e, err := sess.Stat(wctx, r.Path, relOf(clean))
	cancel()
	if err != nil {
		return Entry{}, workerErr(err)
	}
	return entryOf(e), nil
}

func (s *Service) openWorker(ctx context.Context, sess Session, acc Access, rootID, p string) (*os.File, fsworker.Entry, error) {
	clean, r, _, err := s.policy(acc, rootID, p, LevelRead)
	if err != nil {
		return nil, fsworker.Entry{}, err
	}
	wctx, cancel := workerCtx(ctx)
	f, e, err := sess.OpenRead(wctx, r.Path, relOf(clean))
	cancel()
	if err != nil {
		return nil, fsworker.Entry{}, workerErr(err)
	}
	if e.Dir {
		f.Close()
		return nil, fsworker.Entry{}, ErrIsDir
	}
	return f, e, nil
}

// uploadWorker keeps the atomic upload: a hidden temporary file next to the target is written, synced and renamed, so
// a killed upload never leaves a visible partial file. The worker does the writing, not the daemon.
func (s *Service) uploadWorker(ctx context.Context, sess Session, acc Access, rootID, dir, name string, rd io.Reader, overwrite bool) (Entry, error) {
	if err := ValidateName(name); err != nil {
		return Entry{}, err
	}
	cleanDir, r, _, err := s.policy(acc, rootID, dir, LevelWrite)
	if err != nil {
		return Entry{}, err
	}
	if r.ReadOnly {
		return Entry{}, ErrReadOnly
	}
	dirRel := relOf(cleanDir)
	target := joinRel(dirRel, name)
	if e, err := s.statWorker(ctx, sess, acc, rootID, target); err == nil && !overwrite {
		_ = e
		return Entry{}, ErrExists
	}
	tmpRel := joinRel(dirRel, ".yubeos-upload-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	wctx, cancel := workerCtx(ctx)
	tmp, _, err := sess.OpenWrite(wctx, r.Path, tmpRel, true)
	cancel()
	if err != nil {
		return Entry{}, workerErr(err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			// The cleanup is not the request's work: it must still run when the caller is gone.
			uctx, ucancel := workerCtx(context.WithoutCancel(ctxOr(ctx)))
			_ = sess.Remove(uctx, r.Path, tmpRel, false)
			ucancel()
		}
	}()
	if _, err := io.Copy(tmp, rd); err != nil {
		return Entry{}, err
	}
	if err := tmp.Sync(); err != nil {
		return Entry{}, err
	}
	if err := tmp.Close(); err != nil {
		return Entry{}, err
	}
	wctx, cancel = workerCtx(ctx)
	err = sess.Rename(wctx, r.Path, tmpRel, target)
	cancel()
	if err != nil {
		return Entry{}, workerErr(err)
	}
	ok = true
	return s.statWorker(ctx, sess, acc, rootID, target)
}

func (s *Service) mkdirWorker(ctx context.Context, sess Session, acc Access, rootID, dir, name string) (Entry, error) {
	if err := ValidateName(name); err != nil {
		return Entry{}, err
	}
	cleanDir, r, _, err := s.policy(acc, rootID, dir, LevelWrite)
	if err != nil {
		return Entry{}, err
	}
	if r.ReadOnly {
		return Entry{}, ErrReadOnly
	}
	target := joinRel(relOf(cleanDir), name)
	wctx, cancel := workerCtx(ctx)
	err = sess.Mkdir(wctx, r.Path, target)
	cancel()
	if err != nil {
		return Entry{}, workerErr(err)
	}
	e, err := s.statWorker(ctx, sess, acc, rootID, target)
	if err != nil {
		return entryOf(fsworker.Entry{Name: name, Path: target, Dir: true, ModifiedAt: time.Now()}), nil
	}
	return e, nil
}

func (s *Service) renameWorker(ctx context.Context, sess Session, acc Access, rootID, p, newName string) (Entry, error) {
	if err := ValidateName(newName); err != nil {
		return Entry{}, err
	}
	clean, r, _, err := s.policy(acc, rootID, p, LevelWrite)
	if err != nil {
		return Entry{}, err
	}
	if r.ReadOnly {
		return Entry{}, ErrReadOnly
	}
	if clean == "." {
		return Entry{}, ErrInvalidPath
	}
	target := path.Join(path.Dir(clean), newName)
	if target == clean {
		return s.statWorker(ctx, sess, acc, rootID, target)
	}
	wctx, cancel := workerCtx(ctx)
	err = sess.Rename(wctx, r.Path, relOf(clean), relOf(target))
	cancel()
	if err != nil {
		return Entry{}, workerErr(err)
	}
	return s.statWorker(ctx, sess, acc, rootID, target)
}

func (s *Service) deleteWorker(ctx context.Context, sess Session, acc Access, rootID, p string, recursive bool) error {
	clean, r, _, err := s.policy(acc, rootID, p, LevelWrite)
	if err != nil {
		return err
	}
	if r.ReadOnly {
		return ErrReadOnly
	}
	if clean == "." {
		return ErrInvalidPath
	}
	wctx, cancel := workerCtx(ctx)
	defer cancel()
	return workerErr(sess.Remove(wctx, r.Path, relOf(clean), recursive))
}

func (s *Service) readTextWorker(ctx context.Context, sess Session, acc Access, rootID, p string) (TextFile, error) {
	clean, r, level, err := s.policy(acc, rootID, p, LevelRead)
	if err != nil {
		return TextFile{}, err
	}
	if clean == "." {
		return TextFile{}, ErrIsDir
	}
	// lstat first: the worker follows a link that stays inside the root, the local path refuses it, and the two must
	// answer the same way (see editableOf).
	wctx, cancel := workerCtx(ctx)
	info, err := sess.Stat(wctx, r.Path, relOf(clean))
	cancel()
	if err != nil {
		return TextFile{}, workerErr(err)
	}
	if err := editableOf(info); err != nil {
		return TextFile{}, err
	}
	wctx, cancel = workerCtx(ctx)
	f, _, err := sess.OpenRead(wctx, r.Path, relOf(clean))
	cancel()
	if err != nil {
		return TextFile{}, workerErr(err)
	}
	defer f.Close()
	out := TextFile{Path: clean, Name: path.Base(clean), Size: info.Size, MIME: mimeOf(clean),
		ETag: ETag(info.Size, info.ModifiedAt), ModifiedAt: info.ModifiedAt, Writable: level >= LevelWrite && !r.ReadOnly}
	buf, err := io.ReadAll(io.LimitReader(f, MaxEditBytes+1))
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

func (s *Service) writeTextWorker(ctx context.Context, sess Session, acc Access, rootID, p, content, etag string) (TextFile, error) {
	if len(content) > MaxEditBytes {
		return TextFile{}, ErrTooLarge
	}
	clean, r, _, err := s.policy(acc, rootID, p, LevelWrite)
	if err != nil {
		return TextFile{}, err
	}
	if r.ReadOnly {
		return TextFile{}, ErrReadOnly
	}
	if clean == "." {
		return TextFile{}, ErrInvalidPath
	}
	wctx, cancel := workerCtx(ctx)
	info, err := sess.Stat(wctx, r.Path, relOf(clean))
	cancel()
	if err != nil {
		return TextFile{}, workerErr(err)
	}
	if err := editableOf(info); err != nil {
		return TextFile{}, err
	}
	if etag != "" && etag != ETag(info.Size, info.ModifiedAt) {
		return TextFile{}, ErrStale
	}
	// Same-folder temporary file, then rename: the reader never sees a half-written note.
	tmpRel := path.Join(path.Dir(relOf(clean)), ".yubeos-edit-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	wctx, cancel = workerCtx(ctx)
	tmp, _, err := sess.OpenWrite(wctx, r.Path, tmpRel, true)
	cancel()
	if err != nil {
		return TextFile{}, workerErr(err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			uctx, ucancel := workerCtx(context.WithoutCancel(ctxOr(ctx)))
			_ = sess.Remove(uctx, r.Path, tmpRel, false)
			ucancel()
		}
	}()
	if _, err := io.WriteString(tmp, content); err != nil {
		return TextFile{}, err
	}
	if err := tmp.Sync(); err != nil {
		return TextFile{}, err
	}
	if err := tmp.Close(); err != nil {
		return TextFile{}, err
	}
	wctx, cancel = workerCtx(ctx)
	err = sess.Rename(wctx, r.Path, tmpRel, relOf(clean))
	cancel()
	if err != nil {
		return TextFile{}, workerErr(err)
	}
	ok = true
	return s.readTextWorker(ctx, sess, acc, rootID, clean)
}

// mkdirAllWorker creates rel and every missing folder above it, one worker call per level: the worker has no
// MkdirAll on purpose (one request, one path), and an existing folder is not an error here.
func mkdirAllWorker(ctx context.Context, sess Session, root, rel string) error {
	cur := ""
	for _, seg := range strings.Split(strings.Trim(rel, "/"), "/") {
		if seg == "" || seg == "." {
			continue
		}
		cur = joinRel(cur, seg)
		wctx, cancel := workerCtx(ctx)
		err := sess.Mkdir(wctx, root, cur)
		cancel()
		if err != nil && !errors.Is(workerErr(err), ErrExists) {
			return workerErr(err)
		}
	}
	return nil
}

// extractWorker unpacks a ZIP through the worker. The daemon reads the archive (a read inside the root, which the
// packaged unit allows) and the worker writes every member, so an install where only yubeos-priv is allowed to write
// inside the roots still extracts — and the kernel applies the caller's account to every file created.
func (s *Service) extractWorker(ctx context.Context, sess Session, acc Access, rootID, archivePath, destDir string, overwrite bool) (Entry, error) {
	cleanArchive, r, _, err := s.policy(acc, rootID, archivePath, LevelRead)
	if err != nil {
		return Entry{}, err
	}
	cleanDest, _, _, err := s.policy(acc, rootID, destDir, LevelWrite)
	if err != nil {
		return Entry{}, err
	}
	if r.ReadOnly {
		return Entry{}, ErrReadOnly
	}
	if cleanArchive == "." {
		return Entry{}, ErrIsDir
	}
	wctx, cancel := workerCtx(ctx)
	f, e, err := sess.OpenRead(wctx, r.Path, relOf(cleanArchive))
	cancel()
	if err != nil {
		return Entry{}, extractErr("open archive", workerErr(err))
	}
	defer f.Close()
	if e.Dir {
		return Entry{}, ErrIsDir
	}
	info, err := f.Stat()
	if err != nil {
		return Entry{}, extractErr("stat archive", err)
	}
	zr, err := zip.NewReader(f, info.Size())
	if err != nil {
		return Entry{}, fmt.Errorf("%w: %v", ErrArchive, err)
	}
	if len(zr.File) > MaxExtractEntries {
		return Entry{}, fmt.Errorf("%w: archive has more than %d entries", ErrTooLarge, MaxExtractEntries)
	}
	if err := mkdirAllWorker(ctx, sess, r.Path, relOf(cleanDest)); err != nil {
		return Entry{}, extractErr("create destination", err)
	}
	destRel := relOf(cleanDest)
	var written int64
	for _, zf := range zr.File {
		rel, err := CleanPath(zf.Name)
		if err != nil {
			return Entry{}, fmt.Errorf("%w: unsafe archive member %q", ErrInvalidPath, zf.Name)
		}
		if rel == "." {
			continue
		}
		target := joinRel(destRel, rel)
		if zf.FileInfo().IsDir() {
			if err := mkdirAllWorker(ctx, sess, r.Path, target); err != nil {
				return Entry{}, workerErr(err)
			}
			continue
		}
		if !zf.Mode().IsRegular() {
			continue // symlinks, devices and FIFOs are never extracted
		}
		if err := mkdirAllWorker(ctx, sess, r.Path, path.Dir(target)); err != nil {
			return Entry{}, extractErr("create parent folder", err)
		}
		wctx, cancel := workerCtx(ctx)
		out, err := sess.Create(wctx, r.Path, target, overwrite)
		cancel()
		if err != nil {
			return Entry{}, extractErr("create file", workerErr(err))
		}
		rc, err := zf.Open()
		if err != nil {
			out.Close()
			return Entry{}, fmt.Errorf("%w: %v", ErrArchive, err)
		}
		remain := int64(MaxExtractBytes) - written
		n, cerr := io.Copy(out, io.LimitReader(rc, remain+1))
		rc.Close()
		written += n
		if cerr == nil {
			cerr = out.Sync()
		}
		if err := out.Close(); cerr == nil {
			cerr = err
		}
		if cerr != nil {
			s.removeWorkerFile(ctx, sess, r.Path, target)
			return Entry{}, cerr
		}
		if n > remain {
			s.removeWorkerFile(ctx, sess, r.Path, target)
			return Entry{}, fmt.Errorf("%w: archive expands past %d bytes", ErrTooLarge, int64(MaxExtractBytes))
		}
	}
	return Entry{Name: path.Base(cleanDest), Path: cleanDest, Dir: true, ModifiedAt: time.Now()}, nil
}

// removeWorkerFile drops a half-written member. It runs after the request may already be cancelled, so it keeps its
// own short deadline.
func (s *Service) removeWorkerFile(ctx context.Context, sess Session, root, rel string) {
	wctx, cancel := workerCtx(context.WithoutCancel(ctxOr(ctx)))
	defer cancel()
	_ = sess.Remove(wctx, root, rel, false)
}

// ctxOr reads a nil context as "no deadline": an internal caller and a test may pass one.
func ctxOr(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// Archive lists the members with the worker's stat and list, and opens every file for the bytes: the daemon writes the
// ZIP but never reads a user file in the worker path. A selected path is checked against the access model here, as in
// the local path; a symlink, a device and a FIFO are skipped, and an entry that vanished between the stat and the open
// is left out rather than failing the whole archive.
func (s *Service) archiveWorker(ctx context.Context, sess Session, acc Access, rootID string, paths []string, w io.Writer) error {
	_, r, _, err := s.policy(acc, rootID, ".", LevelNone)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(w)
	for _, p := range paths {
		if err := ctxOr(ctx).Err(); err != nil {
			return err
		}
		clean, err := CleanPath(p)
		if err != nil {
			return err
		}
		if clean == "." {
			continue
		}
		if level, _ := s.levelsAt(acc, r, clean); level < LevelRead {
			continue // not shared with the caller at a readable level: leave it out silently
		}
		if err := s.addToWorkerZip(ctx, sess, zw, r.Path, relOf(clean)); err != nil {
			_ = zw.Close()
			return err
		}
	}
	return zw.Close()
}

// addToWorkerZip walks one selected path. A folder is listed page by page and its children are handled the same way,
// so the daemon never recurses inside the filesystem. The stat answer decides: only a regular file is opened.
func (s *Service) addToWorkerZip(ctx context.Context, sess Session, zw *zip.Writer, root, rel string) error {
	if err := ctxOr(ctx).Err(); err != nil {
		return err
	}
	wctx, cancel := workerCtx(ctx)
	info, err := sess.Stat(wctx, root, rel)
	cancel()
	if err != nil {
		if errors.Is(workerErr(err), ErrNotFound) {
			return nil // vanished before it was reached
		}
		return workerErr(err)
	}
	if info.Dir {
		hdr := &zip.FileHeader{Name: rel + "/", Method: zip.Store, Modified: info.ModifiedAt}
		hdr.SetMode(fs.ModeDir | fs.FileMode(permOf(info, 0o755)))
		if _, err := zw.CreateHeader(hdr); err != nil {
			return err
		}
		after := ""
		for {
			wctx, cancel := workerCtx(ctx)
			rows, next, err := sess.List(wctx, root, rel, fsworker.MaxListing, after, "")
			cancel()
			if err != nil {
				return workerErr(err)
			}
			for _, row := range rows {
				if err := s.addToWorkerZip(ctx, sess, zw, root, row.Path); err != nil {
					return err
				}
			}
			if next == "" {
				return nil
			}
			after = next
		}
	}
	if info.Link || !info.Regular {
		return nil // a symlink, a device or a FIFO is never archived
	}
	// Open before the header is written: a member that vanished or that the account cannot open then leaves no
	// half entry behind, and the ZIP never claims a file it does not hold.
	wctx, cancel = workerCtx(ctx)
	f, _, err := sess.OpenRead(wctx, root, rel)
	cancel()
	if err != nil {
		if errors.Is(workerErr(err), ErrNotFound) {
			return nil // vanished between the stat and the open: skip it, do not fail the archive
		}
		return workerErr(err)
	}
	defer f.Close()
	hdr := &zip.FileHeader{Name: rel, Method: zip.Deflate, Modified: info.ModifiedAt}
	hdr.SetMode(fs.FileMode(permOf(info, 0o644)))
	out, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, f)
	return err
}

// permOf keeps an archived member's mode, with a sane default when the worker did not report one.
func permOf(e fsworker.Entry, fallback uint32) uint32 {
	if e.Perm == 0 {
		return fallback
	}
	return e.Perm
}
