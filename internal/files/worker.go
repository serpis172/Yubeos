package files

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strconv"
	"time"

	"github.com/serpis172/Yubeos/internal/fsworker"
)

// This file is ADR-0015 stage 3: when a per-user file worker is available, the operations run as the caller's Linux
// account instead of the daemon's. The daemon keeps the policy decisions it already made (which roots the caller may
// see, which level it has where, which roots are read-only) and the kernel makes the final call: every worker path is
// resolved inside an os.Root opened for that root, with that account's permissions.
//
// Archive and ExtractZip stay in this process for now: they walk and write many members, and moving them needs a
// streaming design of its own. They are read-only and write-only respectively, and both are refused on a read-only
// root; the acceptance test for the two-account case (docs/ROADMAP.md Item 7) stays open until they move too.

// Session is the part of a per-user file worker this package uses. *fsworker.Session implements it; tests use a fake.
// A session is shared by the factory and must not be closed by the caller.
type Session interface {
	List(ctx context.Context, root, rel string, limit int, after, sortBy string) ([]fsworker.Entry, string, error)
	Stat(ctx context.Context, root, rel string) (fsworker.Entry, error)
	OpenRead(ctx context.Context, root, rel string) (*os.File, fsworker.Entry, error)
	OpenWrite(ctx context.Context, root, rel string, create bool) (*os.File, fsworker.Entry, error)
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
// a wedged worker cannot hold an HTTP request forever.
const workerTimeout = 30 * time.Second

// session returns the worker for acc, or nil when this request stays in the daemon: --demo, an API token without a
// Linux account, or a daemon started without the helper.
func (s *Service) session(acc Access) (Session, error) {
	if s.worker == nil {
		return nil, nil
	}
	user := acc.linuxName()
	if user == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	return s.worker.Open(ctx, user)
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

func (s *Service) listWorker(sess Session, acc Access, rootID, dir string, limit int, after, sortBy string) (ListResult, error) {
	clean, r, _, err := s.policy(acc, rootID, dir, LevelNone)
	if err != nil {
		return ListResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	rows, next, err := sess.List(ctx, r.Path, relOf(clean), limit, after, sortBy)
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

func (s *Service) statWorker(sess Session, acc Access, rootID, p string) (Entry, error) {
	clean, r, _, err := s.policy(acc, rootID, p, LevelRead)
	if err != nil {
		return Entry{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	e, err := sess.Stat(ctx, r.Path, relOf(clean))
	if err != nil {
		return Entry{}, workerErr(err)
	}
	return entryOf(e), nil
}

func (s *Service) openWorker(sess Session, acc Access, rootID, p string) (*os.File, fsworker.Entry, error) {
	clean, r, _, err := s.policy(acc, rootID, p, LevelRead)
	if err != nil {
		return nil, fsworker.Entry{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	f, e, err := sess.OpenRead(ctx, r.Path, relOf(clean))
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
func (s *Service) uploadWorker(sess Session, acc Access, rootID, dir, name string, rd io.Reader, overwrite bool) (Entry, error) {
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
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	if _, err := sess.Stat(ctx, r.Path, target); err == nil && !overwrite {
		return Entry{}, ErrExists
	}
	tmpRel := joinRel(dirRel, ".yubeos-upload-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	tmp, _, err := sess.OpenWrite(ctx, r.Path, tmpRel, true)
	if err != nil {
		return Entry{}, workerErr(err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			_ = sess.Remove(context.Background(), r.Path, tmpRel, false)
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
	if err := sess.Rename(ctx, r.Path, tmpRel, target); err != nil {
		return Entry{}, workerErr(err)
	}
	ok = true
	e, err := sess.Stat(ctx, r.Path, target)
	if err != nil {
		return Entry{}, workerErr(err)
	}
	return entryOf(e), nil
}

func (s *Service) mkdirWorker(sess Session, acc Access, rootID, dir, name string) (Entry, error) {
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
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	target := joinRel(relOf(cleanDir), name)
	if err := sess.Mkdir(ctx, r.Path, target); err != nil {
		return Entry{}, workerErr(err)
	}
	e, err := sess.Stat(ctx, r.Path, target)
	if err != nil {
		return entryOf(fsworker.Entry{Name: name, Path: target, Dir: true, ModifiedAt: time.Now()}), nil
	}
	return entryOf(e), nil
}

func (s *Service) renameWorker(sess Session, acc Access, rootID, p, newName string) (Entry, error) {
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
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	if target != clean {
		if err := sess.Rename(ctx, r.Path, relOf(clean), relOf(target)); err != nil {
			return Entry{}, workerErr(err)
		}
	}
	e, err := sess.Stat(ctx, r.Path, relOf(target))
	if err != nil {
		return Entry{}, workerErr(err)
	}
	return entryOf(e), nil
}

func (s *Service) deleteWorker(sess Session, acc Access, rootID, p string, recursive bool) error {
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
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	return workerErr(sess.Remove(ctx, r.Path, relOf(clean), recursive))
}

func (s *Service) readTextWorker(sess Session, acc Access, rootID, p string) (TextFile, error) {
	clean, r, level, err := s.policy(acc, rootID, p, LevelRead)
	if err != nil {
		return TextFile{}, err
	}
	if clean == "." {
		return TextFile{}, ErrIsDir
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	f, e, err := sess.OpenRead(ctx, r.Path, relOf(clean))
	if err != nil {
		return TextFile{}, workerErr(err)
	}
	defer f.Close()
	if e.Dir {
		return TextFile{}, ErrIsDir
	}
	out := TextFile{Path: clean, Name: path.Base(clean), Size: e.Size, MIME: mimeOf(clean),
		ETag: ETag(e.Size, e.ModifiedAt), ModifiedAt: e.ModifiedAt, Writable: level >= LevelWrite && !r.ReadOnly}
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

func (s *Service) writeTextWorker(sess Session, acc Access, rootID, p, content, etag string) (TextFile, error) {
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
	ctx, cancel := context.WithTimeout(context.Background(), workerTimeout)
	defer cancel()
	info, err := sess.Stat(ctx, r.Path, relOf(clean))
	if err != nil {
		return TextFile{}, workerErr(err)
	}
	if info.Dir {
		return TextFile{}, ErrIsDir
	}
	if etag != "" && etag != ETag(info.Size, info.ModifiedAt) {
		return TextFile{}, ErrStale
	}
	// Same-folder temporary file, then rename: the reader never sees a half-written note.
	tmpRel := path.Join(path.Dir(relOf(clean)), ".yubeos-edit-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	tmp, _, err := sess.OpenWrite(ctx, r.Path, tmpRel, true)
	if err != nil {
		return TextFile{}, workerErr(err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			_ = sess.Remove(context.Background(), r.Path, tmpRel, false)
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
	if err := sess.Rename(ctx, r.Path, tmpRel, relOf(clean)); err != nil {
		return TextFile{}, workerErr(err)
	}
	ok = true
	return s.readTextWorker(sess, acc, rootID, clean)
}
