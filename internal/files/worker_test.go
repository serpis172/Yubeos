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

	list, err := svc.List(context.Background(), acc, "r1", ".", 0, "", "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list.Entries) != 2 {
		t.Fatalf("entries = %+v, want notes.txt and music", list.Entries)
	}

	// mkdir, then a folder rename: both go through the worker.
	if _, err := svc.Mkdir(context.Background(), acc, "r1", ".", "docs"); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := svc.Rename(context.Background(), acc, "r1", "docs", "documents"); err != nil {
		t.Fatalf("rename: %v", err)
	}

	// Upload writes a temporary file and renames it: the visible name appears only with the full content.
	e, err := svc.Upload(context.Background(), acc, "r1", "documents", "up.txt", bytesReader("payload"), false)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if e.Size != 7 {
		t.Fatalf("uploaded size = %d, want 7", e.Size)
	}
	if _, err := svc.Upload(context.Background(), acc, "r1", "documents", "up.txt", bytesReader("again"), false); !errors.Is(err, ErrExists) {
		t.Fatalf("a second upload without overwrite = %v, want ErrExists", err)
	}

	// Read, save with the ETag, and a stale save refused.
	tf, err := svc.ReadText(context.Background(), acc, "r1", "documents/up.txt")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if tf.Content != "payload" || tf.ETag == "" {
		t.Fatalf("read = %+v", tf)
	}
	saved, err := svc.WriteText(context.Background(), acc, "r1", "documents/up.txt", "new body", tf.ETag)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if saved.Content != "new body" {
		t.Fatalf("saved content = %q", saved.Content)
	}
	if _, err := svc.WriteText(context.Background(), acc, "r1", "documents/up.txt", "lost", tf.ETag); !errors.Is(err, ErrStale) {
		t.Fatalf("stale save = %v, want ErrStale", err)
	}

	// Download path: a descriptor handed over the socket.
	f, info, err := svc.OpenFile(context.Background(), acc, "r1", "notes.txt")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	f.Close()
	if info.Size() != 5 {
		t.Fatalf("size = %d, want 5", info.Size())
	}

	if err := svc.Delete(context.Background(), acc, "r1", "documents", true); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := svc.Stat(context.Background(), acc, "r1", "documents"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stat after delete = %v, want ErrNotFound", err)
	}
}

func TestWorkerKeepsTheAccessModel(t *testing.T) {
	dir := testRoot(t)
	svc := workerService(t, dir, true)
	acc := workerAccess()

	// A read-only root is refused by the daemon before any write reaches the worker.
	if _, err := svc.Upload(context.Background(), acc, "r1", ".", "x.txt", bytesReader("x"), false); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("upload to a read-only root = %v, want ErrReadOnly", err)
	}
	if _, err := svc.Mkdir(context.Background(), acc, "r1", ".", "nope"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("mkdir on a read-only root = %v, want ErrReadOnly", err)
	}
	// A path with ".." never reaches the worker.
	if _, err := svc.Stat(context.Background(), acc, "r1", "../etc/passwd"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("traversal = %v, want ErrInvalidPath", err)
	}
	// A caller without a Linux account stays on the daemon path: no worker, no refusal.
	if _, err := svc.List(context.Background(), Access{User: "bob", Admin: true}, "r1", ".", 0, "", ""); err != nil {
		t.Fatalf("list without a Linux account: %v", err)
	}
}

func TestWorkerSpawnFailureIsReported(t *testing.T) {
	dir := testRoot(t)
	f := &testFactory{blocked: true}
	svc := NewSpecs([]Spec{{Path: dir}}, false).WithWorker(f)
	if _, err := svc.List(context.Background(), workerAccess(), "r1", ".", 0, "", ""); err == nil {
		t.Fatal("a failed spawn must surface, not fall back silently to the daemon's account")
	}
}

// The local editor path and the worker must answer the same way about a symlink: the kernel check is what differs, not
// the rule. Without the lstat view the worker would happily open the link target and the two paths would disagree.
func TestWorkerRefusesASymlinkAsTextLikeTheDaemon(t *testing.T) {
	dir := testRoot(t)
	if err := os.Symlink("notes.txt", filepath.Join(dir, "notes-link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	acc := workerAccess()
	local := NewSpecs([]Spec{{Path: dir}}, false)
	viaWorker := workerService(t, dir, false)

	if _, err := local.ReadText(context.Background(), acc, "r1", "notes-link.txt"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("local read through a symlink = %v, want ErrInvalidPath", err)
	}
	if _, err := viaWorker.ReadText(context.Background(), acc, "r1", "notes-link.txt"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("worker read through a symlink = %v, want ErrInvalidPath", err)
	}
	if _, err := viaWorker.WriteText(context.Background(), acc, "r1", "notes-link.txt", "x", ""); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("worker save through a symlink = %v, want ErrInvalidPath", err)
	}
	// The link itself is still listed as a link, and the regular file behind it still opens.
	list, err := viaWorker.List(context.Background(), acc, "r1", ".", 0, "", "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var linkSeen bool
	for _, e := range list.Entries {
		if e.Name == "notes-link.txt" {
			linkSeen = e.Link
		}
	}
	if !linkSeen {
		t.Fatalf("the symlink is not flagged in the listing: %+v", list.Entries)
	}
	if _, err := viaWorker.ReadText(context.Background(), acc, "r1", "notes.txt"); err != nil {
		t.Fatalf("regular file: %v", err)
	}
}

// Extraction writes, so it has to run as the caller's account too: the daemon reads the archive, the worker creates the
// folders and the files, exactly as an upload does.
func TestWorkerExtractsAZip(t *testing.T) {
	dir := testRoot(t)
	writeZip(t, filepath.Join(dir, "bundle.zip"), map[string]string{
		"docs/readme.txt":   "hello\n",
		"docs/sub/data.csv": "a,b\n",
	})
	svc := workerService(t, dir, false)
	acc := workerAccess()

	e, err := svc.ExtractZip(context.Background(), acc, "r1", "bundle.zip", "out", false)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if !e.Dir || e.Path != "out" {
		t.Fatalf("entry = %+v, want the folder out", e)
	}
	body, err := os.ReadFile(filepath.Join(dir, "out", "docs", "sub", "data.csv"))
	if err != nil || string(body) != "a,b\n" {
		t.Fatalf("content = %q, err = %v", body, err)
	}
	// A second pass must not overwrite without being asked, and must when it is.
	if _, err := svc.ExtractZip(context.Background(), acc, "r1", "bundle.zip", "out", false); !errors.Is(err, ErrExists) {
		t.Fatalf("second extract = %v, want ErrExists", err)
	}
	if _, err := svc.ExtractZip(context.Background(), acc, "r1", "bundle.zip", "out", true); err != nil {
		t.Fatalf("extract with overwrite: %v", err)
	}
	// zip-slip is refused before the worker sees a member name.
	writeZip(t, filepath.Join(dir, "evil.zip"), map[string]string{"../../escape.txt": "x"})
	if _, err := svc.ExtractZip(context.Background(), acc, "r1", "evil.zip", "out2", false); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("traversal = %v, want ErrInvalidPath", err)
	}
}

// A request that is already cancelled must not sit in the worker until its own timeout: the request context is the one
// that decides.
func TestWorkerCallHonoursTheRequestContext(t *testing.T) {
	svc := workerService(t, testRoot(t), false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.List(ctx, workerAccess(), "r1", ".", 0, "", ""); err == nil {
		t.Fatal("a cancelled request returned a listing")
	}
}

func bytesReader(s string) *strings.Reader { return strings.NewReader(s) }
