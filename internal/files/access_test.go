package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// authzFunc is a tiny stand-in for internal/access.Policy: the package only depends on the interface.
type authzFunc func(user, root, rel string) (path, visible Level, managed bool)

func (f authzFunc) Levels(user, root, rel string) (Level, Level, bool) { return f(user, root, rel) }

type fakeRule struct {
	path  string
	level Level
}

func decide(rules []fakeRule, rel string) (path, visible Level) {
	inside := func(folder string) bool { return folder == "" || rel == folder || strings.HasPrefix(rel, folder+"/") }
	for _, r := range rules {
		// visible counts a rule above rel and a rule below it: the folder appears as soon as something in it is shared.
		if inside(r.path) || rel == "" || strings.HasPrefix(r.path, rel+"/") {
			if r.level > visible {
				visible = r.level
			}
		}
		if inside(r.path) && r.level > path {
			path = r.level
		}
	}
	return path, visible
}

func setupAccessTree(t *testing.T) (svc *Service, dir string) {
	t.Helper()
	dir = t.TempDir()
	for _, d := range []string{"Media/Films", "Media/Private", "Documents"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"Media/Films/a.mkv", "Media/Private/secret.txt", "Documents/notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	svc = NewSpecs([]Spec{{Path: dir, Label: "Media"}}, false).WithAuthorizer(authzFunc(func(user, root, rel string) (Level, Level, bool) {
		if root != dir {
			return LevelNone, LevelNone, false
		}
		switch user {
		case "nobody": // rules exist for the root, none names this account
			return LevelNone, LevelNone, true
		case "legacy": // no Yubeos rule: the configured groups decide
			return LevelNone, LevelNone, false
		case "reader":
			p, v := decide([]fakeRule{{path: "Media/Films", level: LevelRead}}, rel)
			return p, v, true
		case "viewer":
			p, v := decide([]fakeRule{{path: "Media", level: LevelView}}, rel)
			return p, v, true
		}
		return LevelNone, LevelNone, true
	}))
	return svc, dir
}

func entryNames(entries []Entry) string {
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return strings.Join(names, ",")
}

// A rule on a folder hides its siblings and the root shows only the path down to it.
func TestSubtreeRulesFilterListings(t *testing.T) {
	svc, _ := setupAccessTree(t)
	reader := Access{User: "reader", LinuxUser: "reader"}
	roots := svc.Roots(reader)
	if len(roots) != 1 || roots[0].Level != LevelNone {
		t.Fatalf("roots = %+v", roots)
	}
	res, err := svc.List(context.Background(), reader, "r1", "", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := entryNames(res.Entries); got != "Media" {
		t.Fatalf("root listing = %q", got)
	}
	res, err = svc.List(context.Background(), reader, "r1", "Media", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := entryNames(res.Entries); got != "Films" {
		t.Fatalf("Media listing = %q", got)
	}
	res, err = svc.List(context.Background(), reader, "r1", "Media/Films", 0, "", "")
	if err != nil || entryNames(res.Entries) != "a.mkv" {
		t.Fatalf("Films listing = %+v, %v", res, err)
	}
	// A folder the caller has no access to answers exactly like a missing one.
	if _, err := svc.List(context.Background(), reader, "r1", "Documents", 0, "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unshared folder: %v", err)
	}
	if _, _, err := svc.OpenFile(context.Background(), reader, "r1", "Documents/notes.txt"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unshared file: %v", err)
	}
}

// Read opens a file; writing needs the write level and is refused with a distinct error.
func TestLevelsGateReadAndWrite(t *testing.T) {
	svc, dir := setupAccessTree(t)
	reader := Access{User: "reader", LinuxUser: "reader"}
	if f, _, err := svc.OpenFile(context.Background(), reader, "r1", "Media/Films/a.mkv"); err != nil {
		t.Fatalf("read: %v", err)
	} else {
		f.Close()
	}
	if _, err := svc.Upload(context.Background(), reader, "r1", "Media/Films", "new.mkv", strings.NewReader("x"), false); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("upload by a reader: %v", err)
	}
	viewer := Access{User: "viewer", LinuxUser: "viewer"}
	if _, err := svc.List(context.Background(), viewer, "r1", "Media", 0, "", ""); err != nil {
		t.Fatalf("view listing: %v", err)
	}
	if _, _, err := svc.OpenFile(context.Background(), viewer, "r1", "Media/Films/a.mkv"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("download with view only: %v", err)
	}
	for _, op := range []func() error{
		func() error {
			_, err := svc.Upload(context.Background(), viewer, "r1", "Media", "x", strings.NewReader("x"), false)
			return err
		},
		func() error { _, err := svc.Mkdir(context.Background(), viewer, "r1", "Media", "x"); return err },
		func() error {
			_, err := svc.Rename(context.Background(), viewer, "r1", "Media/Films/a.mkv", "b.mkv")
			return err
		},
		func() error { return svc.Delete(context.Background(), viewer, "r1", "Media/Films/a.mkv", false) },
	} {
		if err := op(); !errors.Is(err, ErrAccessDenied) {
			t.Fatalf("write with view only: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "Media", "x")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a denied write reached the disk")
	}
	if _, err := os.Stat(filepath.Join(dir, "Media/Films/a.mkv")); err != nil {
		t.Fatal("a denied rename/delete changed the disk")
	}
}

// A root whose rules never name the caller disappears; a root with no rules keeps using files.roots groups.
func TestUnmanagedRootKeepsConfiguredGroups(t *testing.T) {
	svc, _ := setupAccessTree(t)
	if got := svc.Roots(Access{User: "nobody"}); len(got) != 0 {
		t.Fatalf("nobody sees %+v", got)
	}
	if _, err := svc.List(context.Background(), Access{User: "nobody"}, "r1", "", 0, "", ""); !errors.Is(err, ErrRootNotFound) {
		t.Fatalf("nobody list: %v", err)
	}
	legacy := Access{User: "legacy", LinuxUser: "legacy"}
	res, err := svc.List(context.Background(), legacy, "r1", "", 0, "", "")
	if err != nil || len(res.Entries) != 2 {
		t.Fatalf("legacy listing = %+v, %v", res, err)
	}
}

// An account that exists only in Yubeos has no Linux identity: an unmanaged root is decided by the groups of the mapped
// Linux account, so without one the account sees nothing until a Yubeos rule grants it.
func TestYubeosOnlyAccountSeesOnlyRules(t *testing.T) {
	svc, _ := setupAccessTree(t)
	only := Access{User: "pluto"}
	if got := svc.Roots(only); len(got) != 0 {
		t.Fatalf("a Yubeos-only account sees %+v without any rule", got)
	}
	if _, err := svc.List(context.Background(), only, "r1", "", 0, "", ""); !errors.Is(err, ErrRootNotFound) {
		t.Fatalf("list without a rule: %v", err)
	}
	// The mapped Linux account keeps the historical behaviour: a root without groups is visible to it.
	open := NewSpecs([]Spec{{Path: t.TempDir()}}, false)
	if got := open.Roots(only); len(got) != 0 {
		t.Fatalf("a Yubeos-only account sees an unmanaged root: %+v", got)
	}
	if got := open.Roots(Access{User: "pluto", LinuxUser: "pluto"}); len(got) != 1 {
		t.Fatalf("an account with a Linux identity lost its root: %+v", got)
	}
}

// The administrator role is not filtered by any of this.
func TestAdminBypassesRules(t *testing.T) {
	svc, _ := setupAccessTree(t)
	admin := Access{User: "owner", Admin: true}
	res, err := svc.List(context.Background(), admin, "r1", "Media/Private", 0, "", "")
	if err != nil || entryNames(res.Entries) != "secret.txt" {
		t.Fatalf("admin listing = %+v, %v", res, err)
	}
	if _, _, err := svc.OpenFile(context.Background(), admin, "r1", "Documents/notes.txt"); err != nil {
		t.Fatalf("admin read: %v", err)
	}
}
