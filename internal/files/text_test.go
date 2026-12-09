package files

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadText(t *testing.T) {
	svc, dir := newSvc(t)
	tf, err := svc.ReadText(context.Background(), acc, "r1", "docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if tf.Content != "hello" || tf.Binary || tf.Truncated || tf.MIME != "text/plain" || !tf.Writable {
		t.Fatalf("text file = %+v", tf)
	}
	if tf.ETag == "" || !strings.HasPrefix(tf.ETag, `"`) {
		t.Fatalf("etag = %q", tf.ETag)
	}

	// A NUL byte means binary: no content, so the UI offers a download instead of a broken editor.
	if err := os.WriteFile(filepath.Join(dir, "img.dat"), []byte{0x89, 'P', 'N', 'G', 0, 0, 1}, 0o644); err != nil {
		t.Fatal(err)
	}
	tf, err = svc.ReadText(context.Background(), acc, "r1", "img.dat")
	if err != nil || !tf.Binary || tf.Content != "" {
		t.Fatalf("binary = %+v, %v", tf, err)
	}

	// Folders are not files, and a symlink is never followed through the editor.
	if _, err := svc.ReadText(context.Background(), acc, "r1", "docs"); !errors.Is(err, ErrIsDir) {
		t.Fatalf("folder: %v", err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "passwd")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := svc.ReadText(context.Background(), acc, "r1", "passwd"); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("symlink: %v", err)
	}
}

func TestReadTextTruncates(t *testing.T) {
	svc, dir := newSvc(t)
	if err := os.WriteFile(filepath.Join(dir, "big.log"), bytes.Repeat([]byte("a"), MaxEditBytes+10), 0o644); err != nil {
		t.Fatal(err)
	}
	tf, err := svc.ReadText(context.Background(), acc, "r1", "big.log")
	if err != nil {
		t.Fatal(err)
	}
	if !tf.Truncated || len(tf.Content) != MaxEditBytes || tf.Size != MaxEditBytes+10 {
		t.Fatalf("truncated = %v, %d, %d", tf.Truncated, len(tf.Content), tf.Size)
	}
}

func TestWriteTextIsAtomicAndKeepsMode(t *testing.T) {
	svc, dir := newSvc(t)
	before, err := svc.ReadText(context.Background(), acc, "r1", "docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "docs", "a.txt"), 0o640); err != nil {
		t.Fatal(err)
	}
	before, err = svc.ReadText(context.Background(), acc, "r1", "docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	after, err := svc.WriteText(context.Background(), acc, "r1", "docs/a.txt", "# Ciao\nriga due\n", before.ETag)
	if err != nil {
		t.Fatal(err)
	}
	if after.Content != "# Ciao\nriga due\n" || after.ETag == before.ETag {
		t.Fatalf("after = %+v (before etag %s)", after, before.ETag)
	}
	got, err := os.ReadFile(filepath.Join(dir, "docs", "a.txt"))
	if err != nil || string(got) != "# Ciao\nriga due\n" {
		t.Fatalf("file = %q, %v", got, err)
	}
	info, err := os.Stat(filepath.Join(dir, "docs", "a.txt"))
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, %v", info.Mode(), err)
	}
	// No temporary file is left behind.
	entries, err := os.ReadDir(filepath.Join(dir, "docs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".yubeos-") {
			t.Fatalf("leftover temp file %s", e.Name())
		}
	}
}

func TestWriteTextRefusesStaleETag(t *testing.T) {
	svc, dir := newSvc(t)
	opened, err := svc.ReadText(context.Background(), acc, "r1", "docs/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	// Somebody else writes the file: the open editor must not silently lose that change.
	if err := os.WriteFile(filepath.Join(dir, "docs", "a.txt"), []byte("changed elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.WriteText(context.Background(), acc, "r1", "docs/a.txt", "mine", opened.ETag); !errors.Is(err, ErrStale) {
		t.Fatalf("stale save = %v", err)
	}
	// An empty etag is an explicit "overwrite anyway" (used by a fresh save after a reload).
	if _, err := svc.WriteText(context.Background(), acc, "r1", "docs/a.txt", "mine", ""); err != nil {
		t.Fatalf("forced save = %v", err)
	}
}

func TestWriteTextRefusesMissingAndReadOnly(t *testing.T) {
	svc := readOnlySvc(t)
	if _, err := svc.WriteText(context.Background(), acc, "r1", "docs/missing.txt", "x", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing = %v", err)
	}
	// r2 is configured with mode: ro, so even a save with the right ETag is refused.
	if _, err := svc.WriteText(context.Background(), acc, "r2", "docs/a.txt", "x", ""); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only root = %v", err)
	}
	if _, err := svc.WriteText(context.Background(), acc, "r1", "docs/a.txt", strings.Repeat("x", MaxEditBytes+1), ""); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large = %v", err)
	}
}

// readOnlySvc builds a service with r1 writable and r2 configured with mode: ro.
func readOnlySvc(t *testing.T) *Service {
	t.Helper()
	root := func() string {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "docs", "a.txt"), []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	return NewSpecs([]Spec{
		{Label: "Docs", Path: root()},
		{Label: "Archive", Path: root(), ReadOnly: true},
	}, false)
}
