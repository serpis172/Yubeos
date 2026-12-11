package fsworker

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Serve is the worker loop: read a request, act inside the named root, answer. It returns when the daemon closes the
// socket, when the idle deadline expires or when a malformed frame arrives.
func Serve(conn *net.UnixConn, log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	defer conn.Close()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(IdleTimeout))
		var req Request
		if err := ReadFrame(conn, &req); err != nil {
			switch {
			case errors.Is(err, os.ErrDeadlineExceeded):
				log.Info("fsworker: idle timeout")
				return nil
			case errors.Is(err, io.EOF), errors.Is(err, net.ErrClosed):
				return nil
			}
			_ = WriteFrame(conn, Response{Code: "invalid", Error: err.Error()})
			return err
		}
		resp, fd := handle(req)
		if err := WriteFrame(conn, resp); err != nil {
			if fd != nil {
				_ = fd.Close()
			}
			return err
		}
		if fd != nil {
			if err := sendFD(conn, fd); err != nil {
				log.Warn("fsworker: cannot send the descriptor", "path", req.Path, "err", err)
			}
			_ = fd.Close()
		}
		if req.Op == OpShutdown {
			return nil
		}
	}
}

// handle runs one request. A returned *os.File is handed to sendFD by the caller.
func handle(req Request) (Response, *os.File) {
	switch req.Op {
	case OpPing:
		return Response{}, nil
	case OpList:
		or, clean, err := openRoot(req)
		if err != nil {
			return errResponse(err), nil
		}
		defer or.Close()
		return list(or, clean, req), nil
	case OpStat:
		or, clean, err := openRoot(req)
		if err != nil {
			return errResponse(err), nil
		}
		defer or.Close()
		info, err := or.Lstat(clean)
		if err != nil {
			return errResponse(err), nil
		}
		e := entryOf(path.Base(strings.TrimSuffix(clean, "/")), clean, info)
		return Response{Entry: &e}, nil
	case OpOpen:
		or, clean, err := openRoot(req)
		if err != nil {
			return errResponse(err), nil
		}
		f, err := or.OpenFile(clean, openFlags(req.Flags), 0o600)
		or.Close() // the returned descriptor is independent of the root handle
		if err != nil {
			return errResponse(err), nil
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return errResponse(err), nil
		}
		e := entryOf(path.Base(clean), clean, info)
		return Response{Entry: &e, FD: true}, f
	case OpMkdir:
		or, clean, err := openRoot(req)
		if err != nil {
			return errResponse(err), nil
		}
		defer or.Close()
		if err := or.Mkdir(clean, 0o755); err != nil {
			return errResponse(err), nil
		}
		e := Entry{Name: path.Base(clean), Path: clean, Dir: true, ModifiedAt: time.Now()}
		return Response{Entry: &e}, nil
	case OpRename:
		or, clean, err := openRoot(req)
		if err != nil {
			return errResponse(err), nil
		}
		defer or.Close()
		target, err := cleanRel(req.Target)
		if err != nil {
			return errResponse(err), nil
		}
		if target == "." {
			return errResponse(fs.ErrInvalid), nil
		}
		if err := or.Rename(clean, target); err != nil {
			return errResponse(err), nil
		}
		info, err := or.Lstat(target)
		if err != nil {
			return errResponse(err), nil
		}
		e := entryOf(path.Base(target), target, info)
		return Response{Entry: &e}, nil
	case OpRemove:
		or, clean, err := openRoot(req)
		if err != nil {
			return errResponse(err), nil
		}
		defer or.Close()
		if clean == "." {
			return errResponse(fs.ErrInvalid), nil // never remove the root itself
		}
		if req.Recursive {
			err = or.RemoveAll(clean)
		} else {
			err = or.Remove(clean)
		}
		if err != nil {
			return errResponse(err), nil
		}
		return Response{}, nil
	}
	return Response{Code: "invalid", Error: fmt.Sprintf("unknown op %q", req.Op)}, nil
}

// openRoot validates the root path and the relative path, then opens the root with os.Root, which refuses "..",
// absolute paths and symlink escapes at the kernel-assisted layer.
func openRoot(req Request) (*os.Root, string, error) {
	if req.Root == "" || !filepath.IsAbs(req.Root) || strings.ContainsRune(req.Root, 0) {
		return nil, "", fmt.Errorf("%w: root must be an absolute path", fs.ErrInvalid)
	}
	clean, err := cleanRel(req.Path)
	if err != nil {
		return nil, "", err
	}
	or, err := os.OpenRoot(req.Root)
	if err != nil {
		return nil, "", err
	}
	return or, clean, nil
}

// cleanRel normalises a root-relative path. "..", NUL and anything absolute are refused before the root sees them.
func cleanRel(p string) (string, error) {
	if strings.ContainsRune(p, 0) || strings.HasPrefix(p, "/") || len(p) > 4096 {
		return "", fs.ErrInvalid
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", fs.ErrInvalid
		}
	}
	clean := path.Clean(p)
	if clean == "" || clean == "/" {
		return ".", nil
	}
	return strings.TrimPrefix(clean, "/"), nil
}

// openFlags keeps only the flags a file worker needs; O_PATH, O_TMPFILE, O_DIRECT and friends are refused.
func openFlags(f int) int {
	allowed := os.O_RDONLY | os.O_WRONLY | os.O_RDWR | os.O_CREATE | os.O_EXCL | os.O_TRUNC | os.O_APPEND
	out := f & allowed
	if out&(os.O_WRONLY|os.O_RDWR) == 0 {
		out |= os.O_RDONLY
	}
	return out
}

func list(or *os.Root, clean string, req Request) Response {
	f, err := or.Open(clean)
	if err != nil {
		return errResponse(err)
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if err != nil {
		return errResponse(err)
	}
	base := ""
	if clean != "." {
		base = clean + "/"
	}
	entries := make([]Entry, 0, len(des))
	for _, de := range des {
		info, err := de.Info()
		if err != nil {
			continue // vanished between readdir and stat: skip rather than fail the page
		}
		entries = append(entries, entryOf(de.Name(), base+de.Name(), info))
	}
	sortEntries(entries, req.Sort)
	if req.After != "" {
		entries = afterCursor(entries, req.After, req.Sort)
	}
	limit := req.Limit
	if limit <= 0 || limit > MaxListing {
		limit = 500
	}
	res := Response{Entries: entries}
	if len(entries) > limit {
		res.Entries = entries[:limit]
		res.Next = res.Entries[len(res.Entries)-1].Name
	}
	return res
}

func entryOf(name, rel string, info fs.FileInfo) Entry {
	return Entry{Name: name, Path: rel, Dir: info.IsDir(), Link: info.Mode()&fs.ModeSymlink != 0,
		Regular: info.Mode().IsRegular(), Size: info.Size(), Mode: info.Mode().String(),
		Perm: uint32(info.Mode().Perm()), ModifiedAt: info.ModTime()}
}

func nameLess(a, b string) bool {
	if la, lb := strings.ToLower(a), strings.ToLower(b); la != lb {
		return la < lb
	}
	return a < b
}

func sortEntries(entries []Entry, by string) {
	less := func(i, j int) bool { return nameLess(entries[i].Name, entries[j].Name) }
	switch by {
	case "size":
		less = func(i, j int) bool {
			if a, b := entries[i], entries[j]; a.Dir != b.Dir {
				return a.Dir
			} else if a.Size != b.Size {
				return a.Size > b.Size
			}
			return nameLess(entries[i].Name, entries[j].Name)
		}
	case "date":
		less = func(i, j int) bool {
			if a, b := entries[i], entries[j]; a.Dir != b.Dir {
				return a.Dir
			} else if !a.ModifiedAt.Equal(b.ModifiedAt) {
				return a.ModifiedAt.After(b.ModifiedAt)
			}
			return nameLess(entries[i].Name, entries[j].Name)
		}
	}
	sort.SliceStable(entries, less)
}

func afterCursor(entries []Entry, after, by string) []Entry {
	for i, e := range entries {
		if e.Name == after {
			return entries[i+1:]
		}
	}
	if by == "" || by == "name" {
		i := sort.Search(len(entries), func(i int) bool { return nameLess(after, entries[i].Name) })
		return entries[i:]
	}
	return entries
}

// errResponse maps filesystem errors to the stable codes the daemon returns as problem documents.
func errResponse(err error) Response {
	code := "internal"
	switch {
	case errors.Is(err, fs.ErrNotExist):
		code = "not-found"
	case errors.Is(err, fs.ErrExist):
		code = "exists"
	case errors.Is(err, fs.ErrPermission):
		code = "denied"
	case errors.Is(err, fs.ErrInvalid):
		code = "invalid"
	}
	return Response{Code: code, Error: err.Error()}
}

func sendFD(conn *net.UnixConn, f *os.File) error {
	rights := unix.UnixRights(int(f.Fd()))
	_, _, err := conn.WriteMsgUnix([]byte{0}, rights, nil)
	return err
}

// recvFD reads the descriptor that follows an FD response frame.
func recvFD(conn *net.UnixConn) (*os.File, error) {
	buf := make([]byte, 1)
	oob := make([]byte, unix.CmsgSpace(4))
	_, oobn, _, _, err := conn.ReadMsgUnix(buf, oob)
	if err != nil {
		return nil, err
	}
	msgs, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil {
		return nil, err
	}
	for _, m := range msgs {
		fds, err := unix.ParseUnixRights(&m)
		if err != nil || len(fds) == 0 {
			continue
		}
		return os.NewFile(uintptr(fds[0]), "fsworker"), nil
	}
	return nil, fmt.Errorf("fsworker: response promised a descriptor but none arrived")
}
