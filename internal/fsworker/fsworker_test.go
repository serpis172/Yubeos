package fsworker

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// newPair returns the daemon-side session and the worker-side socket over a real Unix socketpair.
func newPair(t *testing.T) (*Session, *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	clientFile := os.NewFile(uintptr(fds[0]), "client")
	serverFile := os.NewFile(uintptr(fds[1]), "server")
	defer clientFile.Close()
	defer serverFile.Close()
	sess, err := NewSession(clientFile)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	c, err := net.FileConn(serverFile)
	if err != nil {
		t.Fatalf("server conn: %v", err)
	}
	uc, ok := c.(*net.UnixConn)
	if !ok {
		t.Fatalf("server conn is %T", c)
	}
	return sess, uc
}

// startWorker runs Serve in the background for the lifetime of the test.
func startWorker(t *testing.T) *Session {
	t.Helper()
	sess, srv := newPair(t)
	done := make(chan error, 1)
	go func() { done <- Serve(srv, nil) }()
	t.Cleanup(func() {
		_ = sess.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("worker did not stop after the socket closed")
		}
	})
	return sess
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListStatAndBoundedListing(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "b.txt", "two")
	writeFile(t, root, "a.txt", "one")
	writeFile(t, root, "sub/c.txt", "three")
	sess := startWorker(t)
	ctx := context.Background()

	entries, next, err := sess.List(ctx, root, "", 2, "", "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "a.txt" || entries[1].Name != "b.txt" || next != "b.txt" {
		t.Fatalf("first page = %+v next %q", entries, next)
	}
	rest, next2, err := sess.List(ctx, root, "", 10, next, "")
	if err != nil {
		t.Fatalf("list page 2: %v", err)
	}
	if len(rest) != 1 || rest[0].Name != "sub" || !rest[0].Dir || next2 != "" {
		t.Fatalf("second page = %+v next %q", rest, next2)
	}

	st, err := sess.Stat(ctx, root, "a.txt")
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if st.Size != 3 || st.Dir || st.Mode == "" || st.ModifiedAt.IsZero() {
		t.Fatalf("stat = %+v", st)
	}

	// A subdirectory listing names paths relative to the root, not to the listed directory alone.
	sub, _, err := sess.List(ctx, root, "sub", 10, "", "")
	if err != nil || len(sub) != 1 || sub[0].Path != "sub/c.txt" {
		t.Fatalf("sub listing = %+v err %v", sub, err)
	}
}

func TestOpenStreamsThroughDescriptors(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "hello.txt", "hello world")
	sess := startWorker(t)
	ctx := context.Background()

	f, entry, err := sess.OpenRead(ctx, root, "hello.txt")
	if err != nil {
		t.Fatalf("open read: %v", err)
	}
	defer f.Close()
	if entry.Size != 11 {
		t.Fatalf("entry = %+v", entry)
	}
	body, err := io.ReadAll(f)
	if err != nil || string(body) != "hello world" {
		t.Fatalf("body = %q err %v", body, err)
	}

	w, _, err := sess.OpenWrite(ctx, root, "new/dir.txt", false)
	if err == nil {
		_ = w.Close()
		t.Fatal("opening a file in a missing directory must fail")
	}
	if err := sess.Mkdir(ctx, root, "new"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	w, _, err = sess.OpenWrite(ctx, root, "new/dir.txt", true)
	if err != nil {
		t.Fatalf("open write: %v", err)
	}
	if _, err := w.WriteString("written"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	st, err := sess.Stat(ctx, root, "new/dir.txt")
	if err != nil || st.Size != 7 {
		t.Fatalf("written stat = %+v err %v", st, err)
	}

	if err := sess.Rename(ctx, root, "new/dir.txt", "new/renamed.txt"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, err := sess.Stat(ctx, root, "new/dir.txt"); err == nil {
		t.Fatal("the old name survived the rename")
	}
	if err := sess.Remove(ctx, root, "new", true); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := sess.Stat(ctx, root, "new"); err == nil {
		t.Fatal("the removed folder still exists")
	}
}

func TestRefusesEscapesAndBadRoots(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFile(t, outside, "secret", "top secret")
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	sess := startWorker(t)
	ctx := context.Background()

	for _, rel := range []string{"../secret", "/etc/passwd", "escape/secret", "a\x00b"} {
		if _, _, err := sess.OpenRead(ctx, root, rel); err == nil {
			t.Fatalf("open %q escaped the root", rel)
		}
	}
	var fe *Error
	if _, _, err := sess.OpenRead(ctx, root, "../secret"); !errors.As(err, &fe) || fe.Code != "invalid" {
		t.Fatalf("parent escape code = %v", err)
	}

	for _, badRoot := range []string{"", "relative/root", "/etc/passwd\x00"} {
		if _, err := sess.Stat(ctx, badRoot, "x"); err == nil {
			t.Fatalf("root %q was accepted", badRoot)
		}
	}

	if err := sess.Remove(ctx, root, ".", false); err == nil {
		t.Fatal("removing the root itself was accepted")
	}
}

func TestUnknownOpAndOversizedFrame(t *testing.T) {
	sess := startWorker(t)
	ctx := context.Background()
	_, _, err := sess.Call(ctx, Request{Op: "chmod", Root: t.TempDir(), Path: "x"})
	var fe *Error
	if !errors.As(err, &fe) || fe.Code != "invalid" {
		t.Fatalf("unknown op = %v", err)
	}

	// A frame that announces more than MaxFrame bytes stops the worker instead of allocating it.
	sess2, srv := newPair(t)
	done := make(chan error, 1)
	go func() { done <- Serve(srv, nil) }()
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], MaxFrame+1)
	if _, err := sess2.conn.Write(hdr[:]); err != nil {
		t.Fatalf("write header: %v", err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "exceeds the limit") {
			t.Fatalf("serve error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the worker kept waiting after an oversized frame")
	}
	_ = sess2.Close()
}
