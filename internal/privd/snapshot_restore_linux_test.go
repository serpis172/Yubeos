//go:build linux

package privd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/serpis172/Yubeos/internal/priv"
)

// A check-then-open would validate `media` while it is still a real directory and then follow whatever replaced it.
// The descriptor here is taken first and the open still resolves the whole path in one step, so the swap is caught.
func TestOpenNoSymlinkRefusesADirectorySwappedForALink(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	rootfd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(rootfd)

	// The race: the directory is swapped for a symlink after the descriptor was opened, which is exactly the window a
	// Lstat-based check leaves open.
	if err := os.Remove(filepath.Join(root, "media")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "media")); err != nil {
		t.Fatal(err)
	}
	fd, err := openNoSymlink(rootfd, "media/secret.txt", unix.O_RDONLY, 0)
	if err == nil {
		unix.Close(fd)
		t.Fatal("a symlinked parent was followed")
	}
	if !errors.Is(err, unix.ELOOP) {
		t.Fatalf("error = %v, want ELOOP", err)
	}
}

// The fallback used when openat2 is unavailable must refuse the same swap.
func TestOpenNoSymlinkWalkRefusesASymlinkedParent(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "media")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "media")); err != nil {
		t.Fatal(err)
	}
	rootfd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(rootfd)
	fd, err := openNoSymlinkWalk(rootfd, "media/secret.txt", unix.O_RDONLY, 0)
	if err == nil {
		unix.Close(fd)
		t.Fatal("the walk followed a symlinked parent")
	}
	if !errors.Is(err, unix.ELOOP) {
		t.Fatalf("error = %v, want ELOOP", err)
	}
}

// A symlink in an intermediate directory *inside* the snapshot must not be walked through: otherwise a dataset user
// could plant one and have root copy a host file into the dataset.
func TestSnapshotRestoreRefusesASymlinkInsideTheSnapshot(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("host file"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	snap := filepath.Join(root, ".zfs", "snapshot", "s1")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}
	// `media` in the snapshot is a link to a directory outside the dataset; `media` in the live tree is a real one.
	if err := os.Symlink(outside, filepath.Join(snap, "media")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := execZFS
	t.Cleanup(func() { execZFS = orig })
	execZFS = func(_ context.Context, args ...string) ([]byte, error) { return []byte(root + "\n"), nil }

	_, err := callDataset(t, snapshotRestoreFile, snapshotRestoreFileParams{
		Dataset: "tank/media", Snapshot: "s1", Path: "media/secret.txt",
	})
	var pe *priv.Error
	if err == nil || !asPrivError(err, &pe) || pe.Code != priv.CodeInvalidParams {
		t.Fatalf("error = %v, want invalid params", err)
	}
	if _, err := os.Stat(filepath.Join(root, "media", "secret.txt")); !os.IsNotExist(err) {
		t.Fatal("a host file was restored through a symlink inside the snapshot")
	}
}
