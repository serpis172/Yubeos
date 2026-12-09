package fsworker

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync"
	"time"
)

// ErrClosed is returned by a session that has been closed.
var ErrClosed = fmt.Errorf("fsworker: session closed")

// Session drives one worker over the socketpair the helper handed to the daemon. Calls are serialised: a worker
// serves one request at a time, which is what keeps the descriptor and its frame in step.
type Session struct {
	conn *net.UnixConn
	mu   sync.Mutex
	done bool
}

// NewSession wraps the daemon's end of the socketpair. It duplicates the descriptor, so the caller still owns f and
// must close it.
func NewSession(f *os.File) (*Session, error) {
	if f == nil {
		return nil, fmt.Errorf("fsworker: no socket")
	}
	c, err := net.FileConn(f)
	if err != nil {
		return nil, err
	}
	uc, ok := c.(*net.UnixConn)
	if !ok {
		_ = c.Close()
		return nil, fmt.Errorf("fsworker: not a Unix socket")
	}
	return &Session{conn: uc}, nil
}

// Close ends the session. The worker exits on its next read.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return nil
	}
	s.done = true
	return s.conn.Close()
}

// Call sends one request and returns the response, plus the descriptor when the worker opened a file. The caller
// owns that descriptor and must close it.
func (s *Session) Call(ctx context.Context, req Request) (Response, *os.File, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return Response{}, nil, ErrClosed
	}
	deadline, ok := ctx.Deadline()
	if ok {
		_ = s.conn.SetDeadline(deadline)
	} else {
		_ = s.conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	defer func() { _ = s.conn.SetDeadline(time.Time{}) }()
	if err := ctx.Err(); err != nil {
		return Response{}, nil, err
	}
	if err := WriteFrame(s.conn, req); err != nil {
		return Response{}, nil, err
	}
	var resp Response
	if err := ReadFrame(s.conn, &resp); err != nil {
		return Response{}, nil, err
	}
	var fd *os.File
	if resp.FD {
		var err error
		if fd, err = recvFD(s.conn); err != nil {
			return Response{}, nil, err
		}
	}
	if resp.Code != "" {
		if fd != nil {
			_ = fd.Close()
		}
		return resp, nil, &Error{Code: resp.Code, Message: resp.Error}
	}
	return resp, fd, nil
}

// Ping checks that the worker is alive.
func (s *Session) Ping(ctx context.Context) error {
	_, _, err := s.Call(ctx, Request{Op: OpPing})
	return err
}

// List returns one page of rel inside root.
func (s *Session) List(ctx context.Context, root, rel string, limit int, after, sortBy string) ([]Entry, string, error) {
	resp, _, err := s.Call(ctx, Request{Op: OpList, Root: root, Path: rel, Limit: limit, After: after, Sort: sortBy})
	return resp.Entries, resp.Next, err
}

// Stat describes one path.
func (s *Session) Stat(ctx context.Context, root, rel string) (Entry, error) {
	resp, _, err := s.Call(ctx, Request{Op: OpStat, Root: root, Path: rel})
	if err != nil {
		return Entry{}, err
	}
	if resp.Entry == nil {
		return Entry{}, fmt.Errorf("fsworker: stat returned no entry")
	}
	return *resp.Entry, nil
}

// OpenRead opens rel for reading and hands back the file descriptor: bulk data never passes through the frames.
func (s *Session) OpenRead(ctx context.Context, root, rel string) (*os.File, Entry, error) {
	return s.open(ctx, root, rel, os.O_RDONLY)
}

// OpenWrite creates or truncates rel and hands back a writable descriptor.
func (s *Session) OpenWrite(ctx context.Context, root, rel string, create bool) (*os.File, Entry, error) {
	flags := os.O_WRONLY
	if create {
		flags |= os.O_CREATE | os.O_TRUNC
	}
	return s.open(ctx, root, rel, flags)
}

// Create opens rel for writing, truncating an existing file when overwrite is true and refusing one otherwise: the
// O_EXCL answer is the one the extraction budget relies on, exactly as in the daemon.
func (s *Session) Create(ctx context.Context, root, rel string, overwrite bool) (*os.File, error) {
	flags := os.O_WRONLY | os.O_CREATE
	if overwrite {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_EXCL
	}
	f, _, err := s.open(ctx, root, rel, flags)
	return f, err
}

func (s *Session) open(ctx context.Context, root, rel string, flags int) (*os.File, Entry, error) {
	resp, fd, err := s.Call(ctx, Request{Op: OpOpen, Root: root, Path: rel, Flags: flags})
	if err != nil {
		return nil, Entry{}, err
	}
	if fd == nil {
		return nil, Entry{}, fmt.Errorf("fsworker: open returned no descriptor")
	}
	var e Entry
	if resp.Entry != nil {
		e = *resp.Entry
	}
	return fd, e, nil
}

// Mkdir creates a folder inside root.
func (s *Session) Mkdir(ctx context.Context, root, rel string) error {
	_, _, err := s.Call(ctx, Request{Op: OpMkdir, Root: root, Path: rel})
	return err
}

// Rename renames rel to target, both relative to root.
func (s *Session) Rename(ctx context.Context, root, rel, target string) error {
	_, _, err := s.Call(ctx, Request{Op: OpRename, Root: root, Path: rel, Target: target})
	return err
}

// Remove deletes a file or a folder (recursively when recursive is true).
func (s *Session) Remove(ctx context.Context, root, rel string, recursive bool) error {
	_, _, err := s.Call(ctx, Request{Op: OpRemove, Root: root, Path: rel, Recursive: recursive})
	return err
}

// Shutdown asks the worker to exit after answering.
func (s *Session) Shutdown(ctx context.Context) error {
	_, _, err := s.Call(ctx, Request{Op: OpShutdown})
	return err
}
