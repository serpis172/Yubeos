package privd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

func TestSnapshotDiffRunsZfsAndParsesEveryKind(t *testing.T) {
	orig := execZFS
	t.Cleanup(func() { execZFS = orig })
	var got []string
	execZFS = func(_ context.Context, args ...string) ([]byte, error) {
		got = append([]string{}, args...)
		return []byte("M\t/media/a.mkv\n+\t/media/new.bin\n-\t/media/gone.bin\nR\t/media/old\t/media/new\nnonsense\n"), nil
	}
	out, err := callDataset(t, snapshotDiff, snapshotDiffParams{Dataset: "tank/media", Snapshot: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "diff -H tank/media@s1" {
		t.Fatalf("argv = %q", got)
	}
	items := out.(map[string]any)["items"].([]snapshotChange)
	if len(items) != 4 {
		t.Fatalf("items = %+v", items)
	}
	want := []snapshotChange{
		{Kind: "modified", Path: "media/a.mkv"},
		{Kind: "added", Path: "media/new.bin"},
		{Kind: "removed", Path: "media/gone.bin"},
		{Kind: "renamed", Path: "media/old", To: "media/new"},
	}
	for i := range want {
		if items[i] != want[i] {
			t.Errorf("item %d = %+v, want %+v", i, items[i], want[i])
		}
	}

	// A hostile snapshot name never reaches zfs.
	execZFS = func(_ context.Context, args ...string) ([]byte, error) {
		t.Fatalf("zfs ran for an invalid name: %q", args)
		return nil, nil
	}
	if _, err := callDataset(t, snapshotDiff, snapshotDiffParams{Dataset: "tank/media", Snapshot: "../x"}); err == nil {
		t.Fatal("an invalid snapshot name was accepted")
	}
}

// restoreFixture lays out a dataset mounted in a temp directory with one file in snapshot s1 and a different live one.
func restoreFixture(t *testing.T) (root string) {
	t.Helper()
	root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".zfs", "snapshot", "s1", "films"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "films"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".zfs", "snapshot", "s1", "films", "a.mkv"), []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "films", "a.mkv"), []byte("new content"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestSnapshotRestoreCopiesOneFile(t *testing.T) {
	root := restoreFixture(t)
	orig := execZFS
	t.Cleanup(func() { execZFS = orig })
	var calls [][]string
	execZFS = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, append([]string{}, args...))
		if args[0] != "get" {
			t.Fatalf("unexpected zfs command: %v", args)
		}
		return []byte(root + "\n"), nil
	}
	out, err := callDataset(t, snapshotRestoreFile, snapshotRestoreFileParams{
		Dataset: "tank/media", Snapshot: "s1", Path: "/films/a.mkv",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls[0], " ") != "get -H -o value mountpoint tank/media" {
		t.Fatalf("argv = %q", calls[0])
	}
	res := out.(map[string]any)
	if res["path"] != "films/a.mkv" || res["sizeBytes"] != int64(3) {
		t.Fatalf("result = %+v", res)
	}
	content, err := os.ReadFile(filepath.Join(root, "films", "a.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "old" {
		t.Fatalf("content = %q", content)
	}
	fi, err := os.Stat(filepath.Join(root, "films", "a.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, want the snapshot's 0640", fi.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Join(root, "films"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("the temporary file was left behind: %v", entries)
	}
}

func TestSnapshotRestoreRefusesHostileRequests(t *testing.T) {
	root := restoreFixture(t)
	if err := os.MkdirAll(filepath.Join(root, ".zfs", "snapshot", "s1", "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := execZFS
	t.Cleanup(func() { execZFS = orig })
	execZFS = func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] != "get" {
			t.Fatalf("zfs ran for a refused request: %v", args)
		}
		return []byte(root + "\n"), nil
	}
	for _, body := range []snapshotRestoreFileParams{
		{Dataset: "tank/media", Snapshot: "s1", Path: "../etc/passwd"},
		{Dataset: "tank/media", Snapshot: "s1", Path: "/"},
		{Dataset: "tank/media", Snapshot: "s1", Path: "films/.zfs/x"},
		{Dataset: "tank/media", Snapshot: "s1", Path: "films//a.mkv"},
		{Dataset: "tank/media", Snapshot: "s1", Path: "emptydir"},
		{Dataset: "tank/media", Snapshot: "s1", Path: "films/missing.mkv"},
		{Dataset: "tank/media", Snapshot: "../s1", Path: "films/a.mkv"},
	} {
		if _, err := callDataset(t, snapshotRestoreFile, body); err == nil {
			t.Errorf("%+v was accepted", body)
		}
	}
	if content, _ := os.ReadFile(filepath.Join(root, "films", "a.mkv")); string(content) != "new content" {
		t.Fatalf("a refused restore changed the live file: %q", content)
	}

	// A mountpoint placeholder (or `/`) is refused before any file is touched.
	for _, mp := range []string{"none", "legacy", "-", "/", "relative/path"} {
		execZFS = func(_ context.Context, args ...string) ([]byte, error) { return []byte(mp + "\n"), nil }
		if _, err := callDataset(t, snapshotRestoreFile, snapshotRestoreFileParams{
			Dataset: "tank/media", Snapshot: "s1", Path: "films/a.mkv",
		}); err == nil {
			t.Errorf("mountpoint %q was accepted", mp)
		}
	}
}

func TestSnapshotRestoreRefusesASymlinkedParent(t *testing.T) {
	outside := t.TempDir()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".zfs", "snapshot", "s1", "films"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".zfs", "snapshot", "s1", "films", "a.mkv"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The live `films` points somewhere else: restoring through it would write outside the dataset.
	if err := os.Symlink(outside, filepath.Join(root, "films")); err != nil {
		t.Fatal(err)
	}
	orig := execZFS
	t.Cleanup(func() { execZFS = orig })
	execZFS = func(_ context.Context, args ...string) ([]byte, error) { return []byte(root + "\n"), nil }

	_, err := callDataset(t, snapshotRestoreFile, snapshotRestoreFileParams{
		Dataset: "tank/media", Snapshot: "s1", Path: "films/a.mkv",
	})
	var pe *priv.Error
	if err == nil || !asPrivError(err, &pe) || pe.Code != priv.CodeInvalidParams {
		t.Fatalf("error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "a.mkv")); !os.IsNotExist(err) {
		t.Fatal("a file was written outside the dataset")
	}
}
