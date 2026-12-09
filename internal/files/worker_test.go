//go:build unix

package files

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/fsworker"
	"golang.org/x/sys/unix"
)

// The transport is exercised against a real worker (internal/fsworker.Serve over a Unix socketpair): the wire format,
// the refused paths inside os.Root and the descriptor passing are the production ones. Only the credentials differ,
// because a test cannot become another account.
type testFactory struct {
	sess    *fsworker.Session
	blocked bool
}

func (f *testFactory) Open(context.Context, string) (Session, error) {
	if f.blocked {
		return nil, errors.New("files: no worker for this account")
	}
	return f.sess, nil
}

func newTestFactory(t *testing.T) *testFactory {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	clientFile := os.NewFile(uintptr(fds[0]), "client")
	serverFile := os.NewFile(uintptr(fds[1]), "server")
	sess, err := fsworker.NewSession(clientFile)
	_ = clientFile.Close()
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	srv, err := net.FileConn(serverFile)
	_ = serverFile.Close()
	if err != nil {
		t.Fatalf("server conn: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = fsworker.Serve(srv.(*net.UnixConn), nil)
	}()
	t.Cleanup(func() {
		_ = sess.Close()
		<-done
	})
	return &testFactory{sess: sess}
}

func testRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "music"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func workerService(t *testing.T, dir string, readOnly bool) *Service {
	t.Helper()
	return NewSpecs([]Spec{{Path: dir, ReadOnly: readOnly}}, false).WithWorker(newTestFactory(t))
}

func workerAccess() Access { return Access{User: "bob", Admin: true, LinuxUser: "bob"} }

func TestWorkerCoversTheExplorer(t *testing.T) {
	dir := testRoot(t)
	svc := workerService(t, dir, false)
	acc := workerAccess()

	list, err := svc.List(acc, "r1", ".", 0, "", "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Entries) != 2 {
		t.Fatalf("entries = %+v, want notes.txt and music", list.Entries)
	}

	// mkdir, then a folder rename: both go through the worker.
	if _, err := svc.Mkdir(acc, "r1", ".", "docs"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := svc.Rename(acc, "r1", "docs", "documents"); err != nil {
		t.Fatalf("rename: %v", err)
	}

	// Upload writes a temporary file and renames it: the visible name appears only with the full content.
	e, err := svc.Upload(acc, "r1", "documents", "up.txt", bytesReader("payload"), false)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if e.Size != 7 {
		t.Fatalf("uploaded size = %d, want 7", e.Size)
	}
	if _, err := svc.Upload(acc, "r1", "documents", "up.txt", bytesReader("again"), false); !errors.Is(err, ErrExists) {
		t.Fatalf("a second upload without overwrite = %v, want ErrExists", err)
	}

	// Read, save with the ETag, and a stale save refused.
	tf, err := svc.ReadText(acc, "r1", "documents/up.txt")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if tf.Content != "payload" || tf.ETag == "" {
		t.Fatalf("read = %+v", tf)
	}
	saved, err := svc.WriteText(acc, "r1", "documents/up.txt", "new body", tf.ETag)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if saved.Content != "new body" {
		t.Fatalf("saved content = %q", saved.Content)
	}
	if _, err := svc.WriteText(acc, "r1", "documents/up.txt", "lost", tf.ETag); !errors.Is(err, ErrStale) {
		t.Fatalf("stale save = %v, want ErrStale", err)
	}

	// Download path: a descriptor handed over the socket.
	f, info, err := svc.OpenFile(acc, "r1", "notes.txt")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	f.Close()
	if info.Size() != 5 {
		t.Fatalf("size = %d, want 5", info.Size())
	}

	if err := svc.Delete(acc, "r1", "documents", true); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.Stat(acc, "r1", "documents"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stat after delete = %v, want ErrNotFound", err)
	}
}

func TestWorkerKeepsTheAccessModel(t *testing.T) {
	dir := testRoot(t)
	svc := workerService(t, dir, true)
	acc := workerAccess()

	// A read-only root is refused by the daemon before any write reaches the worker.
	if _, err := svc.Upload(acc, "r1", ".", "x.txt", bytesReader("x"), false); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("upload to a read-only root = %v, want ErrReadOnly", err)
	}
	if _, err := svc.Mkdir(acc, "r1", ".", "nope"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("mkdir on a read-only root = %v, want ErrReadOnly", err)
	}
	// A path with ".." never reaches the worker.
	if _, err := svc.Stat(acc, "r1", "../etc/passwd"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("traversal = %v, want ErrInvalidPath", err)
	}
	// A caller without a Linux account stays on the daemon path: no worker, no refusal.
	if _, err := svc.List(Access{User: "bob", Admin: true}, "r1", ".", 0, "", ""); err != nil {
		t.Fatalf("list without a Linux account: %v", err)
	}
}

func TestWorkerSpawnFailureIsReported(t *testing.T) {
	dir := testRoot(t)
	f := &testFactory{blocked: true}
	svc := NewSpecs([]Spec{{Path: dir}}, false).WithWorker(f)
	if _, err := svc.List(workerAccess(), "r1", ".", 0, "", ""); err == nil {
		t.Fatal("a failed spawn must surface, not fall back silently to the daemon's account")
	}
}

func bytesReader(s string) *strings.Reader { return strings.NewReader(s) }
