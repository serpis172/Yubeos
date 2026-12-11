//go:build unix

package files

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/serpis172/Yubeos/internal/fsworker"
	"golang.org/x/sys/unix"
)

// zipNames returns the member names of a ZIP in the order they were written.
func zipNames(t *testing.T, b []byte) []string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names
}

func contains(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

// The ZIP download has to run as the caller's account too (TD-042): if it stayed in the daemon, a file the caller may
// not read would still be archived. The worker opens every member, so this archive is assembled from descriptors.
func TestWorkerArchivesAZip(t *testing.T) {
	dir := testRoot(t)
	if err := os.MkdirAll(filepath.Join(dir, "music", "live"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "music", "live", "set.txt"), []byte("encore"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("notes.txt", filepath.Join(dir, "notes-link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Skipf("FIFO unavailable: %v", err)
	}
	svc := workerService(t, dir, false)

	var buf bytes.Buffer
	if err := svc.Archive(context.Background(), workerAccess(), "r1", []string{"music", "notes.txt"}, &buf); err != nil {
		t.Fatalf("archive: %v", err)
	}
	names := zipNames(t, buf.Bytes())
	for _, want := range []string{"music/", "music/live/", "music/live/set.txt", "notes.txt"} {
		if !contains(names, want) {
			t.Fatalf("archive misses %q: %v", want, names)
		}
	}
	for _, bad := range []string{"pipe", "notes-link.txt"} {
		if contains(names, bad) {
			t.Fatalf("archive contains %q: %v", bad, names)
		}
	}
}

// A selected symlink is skipped, exactly as in the local path. The link target stays a readable file.
func TestWorkerArchiveSkipsASelectedSymlink(t *testing.T) {
	dir := testRoot(t)
	if err := os.Symlink("notes.txt", filepath.Join(dir, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	svc := workerService(t, dir, false)

	var buf bytes.Buffer
	if err := svc.Archive(context.Background(), workerAccess(), "r1", []string{"link.txt"}, &buf); err != nil {
		t.Fatalf("archive: %v", err)
	}
	if names := zipNames(t, buf.Bytes()); len(names) != 0 {
		t.Fatalf("archive contains a symlink: %v", names)
	}
}

// A member the account cannot open fails the archive: silently shipping a partial ZIP would hide a permission problem.
func TestWorkerArchiveFailsOnAnUnreadableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read a 0000 file")
	}
	dir := testRoot(t)
	secret := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(secret, []byte("top secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(secret, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(secret, 0o600) })
	svc := workerService(t, dir, false)

	var buf bytes.Buffer
	err := svc.Archive(context.Background(), workerAccess(), "r1", []string{"secret.txt"}, &buf)
	if !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("archive of an unreadable file = %v, want ErrAccessDenied", err)
	}
	if contains(zipNames(t, buf.Bytes()), "secret.txt") {
		t.Fatal("the unreadable file reached the archive")
	}
}

// A file that disappears between the stat and the open is skipped: the archive of the rest still succeeds.
func TestWorkerArchiveSkipsAMemberThatVanished(t *testing.T) {
	dir := testRoot(t)
	if err := os.WriteFile(filepath.Join(dir, "gone.txt"), []byte("here now"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := newTestFactory(t)
	sess := &vanishingSession{Session: base.sess, root: dir, victim: "gone.txt"}
	svc := NewSpecs([]Spec{{Path: dir}}, false).WithWorker(fixedFactory{sess})

	var buf bytes.Buffer
	if err := svc.Archive(context.Background(), workerAccess(), "r1", []string{"gone.txt", "notes.txt"}, &buf); err != nil {
		t.Fatalf("archive: %v", err)
	}
	names := zipNames(t, buf.Bytes())
	if contains(names, "gone.txt") {
		t.Fatalf("the vanished member is in the archive: %v", names)
	}
	if !contains(names, "notes.txt") {
		t.Fatalf("the archive lost the other member: %v", names)
	}
}

// archiveIsWorkerOnly proves the daemon cannot fall back to reading the root itself: the fake session has no relation
// to the files on disk, and only its entry may reach the ZIP.
func TestArchiveReadsThroughTheWorkerOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "on-disk.txt"), []byte("local read"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeSession{entry: fsworker.Entry{Name: "from-worker.txt", Path: "from-worker.txt", Regular: true},
		body: "worker read"}
	svc := NewSpecs([]Spec{{Path: dir}}, false).WithWorker(fixedFactory{f})

	var buf bytes.Buffer
	if err := svc.Archive(context.Background(), workerAccess(), "r1", []string{"from-worker.txt"}, &buf); err != nil {
		t.Fatalf("archive: %v", err)
	}
	names := zipNames(t, buf.Bytes())
	if !contains(names, "from-worker.txt") || contains(names, "on-disk.txt") {
		t.Fatalf("the daemon did not read through the worker: %v", names)
	}
}

type fixedFactory struct{ sess Session }

func (f fixedFactory) Open(context.Context, string) (Session, error) { return f.sess, nil }

// vanishingSession deletes a member right after the stat answer, which is the race the archive has to survive.
type vanishingSession struct {
	Session
	root   string
	victim string
}

func (v *vanishingSession) Stat(ctx context.Context, root, rel string) (fsworker.Entry, error) {
	e, err := v.Session.Stat(ctx, root, rel)
	if err == nil && rel == v.victim {
		_ = os.Remove(filepath.Join(v.root, filepath.FromSlash(rel)))
	}
	return e, err
}

// fakeSession answers from memory: the archive's content can then only come from these calls.
type fakeSession struct {
	entry fsworker.Entry
	body  string
}

func (f *fakeSession) List(context.Context, string, string, int, string, string) ([]fsworker.Entry, string, error) {
	return []fsworker.Entry{f.entry}, "", nil
}

func (f *fakeSession) Stat(context.Context, string, string) (fsworker.Entry, error) {
	return f.entry, nil
}

func (f *fakeSession) OpenRead(context.Context, string, string) (*os.File, fsworker.Entry, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, fsworker.Entry{}, err
	}
	go func() {
		_, _ = w.WriteString(f.body)
		_ = w.Close()
	}()
	return r, f.entry, nil
}

func (f *fakeSession) OpenWrite(context.Context, string, string, bool) (*os.File, fsworker.Entry, error) {
	return nil, fsworker.Entry{}, errors.New("not used")
}

func (f *fakeSession) Create(context.Context, string, string, bool) (*os.File, error) {
	return nil, errors.New("not used")
}

func (f *fakeSession) Mkdir(context.Context, string, string) error { return errors.New("not used") }
func (f *fakeSession) Rename(context.Context, string, string, string) error {
	return errors.New("not used")
}
func (f *fakeSession) Remove(context.Context, string, string, bool) error {
	return errors.New("not used")
}
