package files

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeZip(t *testing.T, path string, members map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	// Write in a stable order so a failure is reproducible.
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			if names[j] < names[i] {
				names[i], names[j] = names[j], names[i]
			}
		}
	}
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(members[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractZipWritesFilesAndFolders(t *testing.T) {
	dir := t.TempDir()
	svc := NewSpecs([]Spec{{Path: dir, Label: "Docs"}}, false)
	writeZip(t, filepath.Join(dir, "bundle.zip"), map[string]string{
		"docs/readme.txt":   "hello\n",
		"docs/sub/data.csv": "a,b\n1,2\n",
	})
	acc := Access{User: "alice", LinuxUser: "alice"}
	e, err := svc.ExtractZip(context.Background(), acc, "r1", "bundle.zip", "out", false)
	if err != nil {
		t.Fatalf("ExtractZip: %v", err)
	}
	if !e.Dir || e.Path != "out" {
		t.Fatalf("entry = %+v, want folder out", e)
	}
	body, err := os.ReadFile(filepath.Join(dir, "out", "docs", "sub", "data.csv"))
	if err != nil {
		t.Fatalf("extracted file: %v", err)
	}
	if string(body) != "a,b\n1,2\n" {
		t.Fatalf("content = %q", body)
	}
}

func TestExtractZipRefusesTraversal(t *testing.T) {
	dir := t.TempDir()
	svc := NewSpecs([]Spec{{Path: dir, Label: "Docs"}}, false)
	writeZip(t, filepath.Join(dir, "evil.zip"), map[string]string{"../../escape.txt": "x"})
	_, err := svc.ExtractZip(context.Background(), Access{User: "alice", LinuxUser: "alice"}, "r1", "evil.zip", "out", false)
	if !errors.Is(err, ErrInvalidPath) {
		t.Fatalf("err = %v, want ErrInvalidPath", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "..", "escape.txt")); err == nil {
		t.Fatal("file escaped the root")
	}
}

func TestExtractZipNeedsOverwriteForExistingFiles(t *testing.T) {
	dir := t.TempDir()
	svc := NewSpecs([]Spec{{Path: dir, Label: "Docs"}}, false)
	writeZip(t, filepath.Join(dir, "bundle.zip"), map[string]string{"a.txt": "new"})
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "a.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	acc := Access{User: "alice", LinuxUser: "alice"}
	if _, err := svc.ExtractZip(context.Background(), acc, "r1", "bundle.zip", "docs", false); !errors.Is(err, ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	if _, err := svc.ExtractZip(context.Background(), acc, "r1", "bundle.zip", "docs", true); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "docs", "a.txt"))
	if err != nil || string(body) != "new" {
		t.Fatalf("content = %q, err = %v", body, err)
	}
}

func TestExtractZipRefusesReadOnlyRoot(t *testing.T) {
	dir := t.TempDir()
	svc := NewSpecs([]Spec{{Path: dir, ReadOnly: true}}, false)
	writeZip(t, filepath.Join(dir, "bundle.zip"), map[string]string{"a.txt": "x"})
	_, err := svc.ExtractZip(context.Background(), Access{User: "alice", LinuxUser: "alice"}, "r1", "bundle.zip", "out", false)
	if !errors.Is(err, ErrReadOnly) {
		t.Fatalf("err = %v, want ErrReadOnly", err)
	}
}
