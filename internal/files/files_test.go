package files

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// acc is the caller the unit tests use; the visibility tests build their own services.
var acc = Access{User: "tester", LinuxUser: "tester"}

func newSvc(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docs", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "sub", "b.bin"), bytes.Repeat([]byte("x"), 1024), 0o644); err != nil {
		t.Fatal(err)
	}
	return New([]string{dir}, false), dir
}

func TestCleanPath(t *testing.T) {
	ok := map[string]string{"": ".", "/": ".", "a/b": "a/b", "/a//b/": "a/b", "./a": "a", "a/./b": "a/b"}
	for in, want := range ok {
		got, err := CleanPath(in)
		if err != nil || got != want {
			t.Fatalf("CleanPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"..", "../etc/passwd", "a/../../b", "a\x00b"} {
		if _, err := CleanPath(bad); !errors.Is(err, ErrInvalidPath) {
			t.Fatalf("CleanPath(%q) accepted", bad)
		}
	}
}

func TestListAndPaging(t *testing.T) {
	svc, _ := newSvc(t)
	roots := svc.Roots(acc)
	if len(roots) != 1 || roots[0].ID != "r1" {
		t.Fatalf("roots = %+v", roots)
	}
	res, err := svc.List(context.Background(), acc, "r1", "docs", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 2 {
		t.Fatalf("entries = %+v", res.Entries)
	}
	if res.Entries[0].Name != "a.txt" || res.Entries[0].Dir || res.Entries[0].MIME != "text/plain" {
		t.Fatalf("first = %+v", res.Entries[0])
	}
	if !res.Entries[1].Dir {
		t.Fatalf("sub not marked as dir: %+v", res.Entries[1])
	}
	page, err := svc.List(context.Background(), acc, "r1", "docs", 1, "", "")
	if err != nil || len(page.Entries) != 1 || page.Next != "a.txt" {
		t.Fatalf("page = %+v, %v", page, err)
	}
	next, err := svc.List(context.Background(), acc, "r1", "docs", 1, page.Next, "")
	if err != nil || len(next.Entries) != 1 || next.Entries[0].Name != "sub" {
		t.Fatalf("second page = %+v, %v", next, err)
	}
	if _, err := svc.List(context.Background(), acc, "nope", "docs", 0, "", ""); !errors.Is(err, ErrRootNotFound) {
		t.Fatalf("unknown root: %v", err)
	}
	if _, err := svc.List(context.Background(), acc, "r1", "missing", 0, "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing dir: %v", err)
	}
	if _, err := svc.List(context.Background(), acc, "r1", "docs/a.txt", 0, "", ""); err == nil {
		t.Fatal("listing a file succeeded")
	}
}

func TestSymlinkEscapeRefused(t *testing.T) {
	svc, dir := newSvc(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("top secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "secret-link")); err != nil {
		t.Fatal(err)
	}
	f, _, err := svc.OpenFile(context.Background(), acc, "r1", "secret-link")
	if err == nil {
		f.Close()
		t.Fatal("followed a symlink out of the root")
	}
	if _, _, err := svc.OpenFile(context.Background(), acc, "r1", "escape/secret"); err == nil {
		t.Fatal("traversed a symlinked directory out of the root")
	}
	res, err := svc.List(context.Background(), acc, "r1", ".", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range res.Entries {
		if e.Name == "escape" && !e.Link {
			t.Fatal("symlink not flagged")
		}
	}
}

func TestUploadIsAtomicAndReplaceable(t *testing.T) {
	svc, dir := newSvc(t)
	if _, err := svc.Upload(context.Background(), acc, "r1", "docs", "new.txt", strings.NewReader("v1"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Upload(context.Background(), acc, "r1", "docs", "new.txt", strings.NewReader("v2"), false); !errors.Is(err, ErrExists) {
		t.Fatalf("overwrite without consent: %v", err)
	}
	e, err := svc.Upload(context.Background(), acc, "r1", "docs", "new.txt", strings.NewReader("v2"), true)
	if err != nil || e.Size != 2 {
		t.Fatalf("replace = %+v, %v", e, err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "docs", "new.txt"))
	if err != nil || string(body) != "v2" {
		t.Fatalf("content = %q, %v", body, err)
	}
	temps, _ := filepath.Glob(filepath.Join(dir, "docs", ".yubeos-upload-*"))
	if len(temps) != 0 {
		t.Fatalf("temporary upload files left behind: %v", temps)
	}
	failing := errReader{}
	if _, err := svc.Upload(context.Background(), acc, "r1", "docs", "broken.txt", failing, false); err == nil {
		t.Fatal("failed upload reported success")
	}
	if _, err := os.Stat(filepath.Join(dir, "docs", "broken.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("failed upload left a visible partial file")
	}
	if _, err := svc.Upload(context.Background(), acc, "r1", "docs", "../evil", strings.NewReader("x"), false); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("bad name: %v", err)
	}
	if _, err := svc.Upload(context.Background(), acc, "r1", "nope", "x", strings.NewReader("x"), false); err == nil {
		t.Fatal("upload into a missing directory succeeded")
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestMkdirRenameDelete(t *testing.T) {
	svc, dir := newSvc(t)
	if _, err := svc.Mkdir(context.Background(), acc, "r1", "docs", "fresh"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Mkdir(context.Background(), acc, "r1", "docs", "fresh"); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate mkdir: %v", err)
	}
	if _, err := svc.Rename(context.Background(), acc, "r1", "docs/a.txt", "renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "docs", "renamed.txt")); err != nil {
		t.Fatal("rename did not move the file")
	}
	if err := svc.Delete(context.Background(), acc, "r1", "docs/sub", false); err == nil {
		t.Fatal("non-recursive delete removed a non-empty directory")
	}
	if err := svc.Delete(context.Background(), acc, "r1", "docs/sub", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "docs", "sub")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("recursive delete left the directory")
	}
	if err := svc.Delete(context.Background(), acc, "r1", ".", true); !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("deleting the root was allowed: %v", err)
	}
}

func TestArchiveSkipsSymlinks(t *testing.T) {
	svc, dir := newSvc(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "docs", "link")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := svc.Archive(context.Background(), acc, "r1", []string{"docs"}, &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range zr.File {
		names = append(names, f.Name)
		if strings.Contains(f.Name, "secret") || strings.HasSuffix(f.Name, "link") {
			t.Fatalf("archive contains a symlink or its target: %v", names)
		}
	}
	if len(names) < 3 {
		t.Fatalf("archive too small: %v", names)
	}
}

// Walking every page must visit each entry exactly once, whatever the sort order and the case of the names.
func TestPagingVisitsEveryEntryOnce(t *testing.T) {
	dir := t.TempDir()
	names := []string{"apple", "Banana", "cherry", "Zebra", "alpha", "Alpha", "beta", "Beta", "mango", "Mango", "x", "X"}
	for i, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), bytes.Repeat([]byte("x"), (i%3)*10), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := New([]string{dir}, false)
	for _, by := range []string{"", "name", "size", "date"} {
		seen := map[string]int{}
		after := ""
		for pages := 0; ; pages++ {
			if pages > len(names) {
				t.Fatalf("sort %q: pagination does not terminate", by)
			}
			res, err := svc.List(context.Background(), acc, "r1", ".", 5, after, by)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range res.Entries {
				seen[e.Name]++
			}
			if res.Next == "" {
				break
			}
			after = res.Next
		}
		if len(seen) != len(names) {
			t.Fatalf("sort %q: saw %d distinct names, want %d (%v)", by, len(seen), len(names), seen)
		}
		for n, c := range seen {
			if c != 1 {
				t.Fatalf("sort %q: %q returned %d times", by, n, c)
			}
		}
	}
}

func TestPagingCursorSurvivesDeletedEntry(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a", "B", "c", "D"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := New([]string{dir}, false)
	res, err := svc.List(context.Background(), acc, "r1", ".", 2, "", "name")
	if err != nil || res.Next != "B" {
		t.Fatalf("page 1 = %+v, %v", res, err)
	}
	if err := os.Remove(filepath.Join(dir, "B")); err != nil {
		t.Fatal(err)
	}
	next, err := svc.List(context.Background(), acc, "r1", ".", 2, res.Next, "name")
	if err != nil || len(next.Entries) != 2 || next.Entries[0].Name != "c" {
		t.Fatalf("page 2 = %+v, %v", next, err)
	}
}
