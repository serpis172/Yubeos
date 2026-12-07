package storage

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestNormalizeSnapshotPath(t *testing.T) {
	ok := map[string]string{
		"films/a.mkv":    "films/a.mkv",
		"/films/a.mkv":   "films/a.mkv",
		"a":              "a",
		"dir/with space": "dir/with space",
	}
	for in, want := range ok {
		got, err := NormalizeSnapshotPath(in)
		if err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "/", "a/../b", "../etc/passwd", "a//b", "a/./b", ".zfs/x", "a/.zfs/x", "a\x00b", "a\nb"} {
		if got, err := NormalizeSnapshotPath(in); err == nil {
			t.Errorf("%q was accepted as %q", in, got)
		}
	}
}

func TestRestoreSnapshotFileNeedsTheTypedName(t *testing.T) {
	mock := NewMock()
	if err := mock.WriteFile("tank/media", "a.txt", []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := mock.CreateSnapshot(context.Background(), "tank/media", "s1"); err != nil {
		t.Fatal(err)
	}
	if err := mock.WriteFile("tank/media", "a.txt", []byte("new")); err != nil {
		t.Fatal(err)
	}
	svc := &Service{B: mock}

	if _, err := svc.RestoreSnapshotFile(context.Background(), "tank/media", "s1", "a.txt", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty typed = %v", err)
	}
	if _, err := svc.RestoreSnapshotFile(context.Background(), "tank/media", "s1", "../a.txt", "tank/media@s1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("hostile path = %v", err)
	}
	if content, _ := mock.FileContent("tank/media", "a.txt"); string(content) != "new" {
		t.Fatalf("a refused restore changed the file: %q", content)
	}

	got, err := svc.RestoreSnapshotFile(context.Background(), "tank/media", "s1", "/a.txt", "tank/media@s1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "a.txt" || got.SizeBytes != 3 || got.Dataset != "tank/media" || got.Snapshot != "s1" {
		t.Fatalf("restore = %+v", got)
	}
	if content, _ := mock.FileContent("tank/media", "a.txt"); string(content) != "old" {
		t.Fatalf("content = %q", content)
	}
}

func TestDiffSnapshotFiltersAndCapsPaths(t *testing.T) {
	mock := NewMock()
	mock.WriteFile("tank/media", "a.txt", []byte("old"))
	mock.CreateSnapshot(context.Background(), "tank/media", "s1")
	mock.WriteFile("tank/media", "b.txt", []byte("added"))
	svc := &Service{B: mock}

	items, err := svc.DiffSnapshot(context.Background(), "tank/media", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Kind != SnapshotAdded || items[0].Path != "b.txt" {
		t.Fatalf("diff = %+v", items)
	}
	if _, err := svc.DiffSnapshot(context.Background(), "tank/media", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing snapshot = %v", err)
	}
	if _, err := svc.DiffSnapshot(context.Background(), "tank/media", "../s1"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad snapshot name = %v", err)
	}
}

func TestSnapshotFilesWithoutABackend(t *testing.T) {
	svc := &Service{}
	if _, err := svc.DiffSnapshot(context.Background(), "tank/media", "s1"); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("diff = %v", err)
	}
	if _, err := svc.RestoreSnapshotFile(context.Background(), "tank/media", "s1", "a.txt", "tank/media@s1"); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("restore = %v", err)
	}
}

func TestSnapshotDiffKeepsOnlyTheFirstEntries(t *testing.T) {
	mock := NewMock()
	mock.WriteFile("tank/media", "a.txt", nil)
	mock.CreateSnapshot(context.Background(), "tank/media", "s1")
	for i := 0; i < MaxSnapshotDiffEntries+10; i++ {
		_ = mock.WriteFile("tank/media", fmt.Sprintf("f%04d.txt", i), []byte("x"))
	}
	svc := &Service{B: mock}
	items, err := svc.DiffSnapshot(context.Background(), "tank/media", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) > MaxSnapshotDiffEntries {
		t.Fatalf("items = %d, want at most %d", len(items), MaxSnapshotDiffEntries)
	}
}
