package access

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/files"
)

func newStore(t *testing.T) Store {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := d.ExecContext(ctx, `INSERT INTO users_meta(username, uid, role, enabled, created_at) VALUES
		('alice',1000,'admin',1,0),('bob',1001,'user',1,0),('carol',1002,'user',1,0)`); err != nil {
		t.Fatal(err)
	}
	return Store{DB: d.DB}
}

// The three rights are cumulative and a rule covers everything below its folder; a more specific rule raises the level
// but never lowers it (there are no deny rules).
func TestRulesAreInherited(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	if _, err := st.CreateGroup(ctx, "famiglia", "casa"); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"alice", "bob"} {
		if err := st.AddMember(ctx, "famiglia", u); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []Rule{
		{Root: "/mnt/media", SubjectKind: SubjectGroup, Subject: "famiglia", Level: files.LevelView},
		{Root: "/mnt/media", Path: "Films", SubjectKind: SubjectGroup, Subject: "famiglia", Level: files.LevelRead},
		{Root: "/mnt/media", Path: "Films/4K", SubjectKind: SubjectUser, Subject: "bob", Level: files.LevelWrite},
	} {
		if _, err := st.SetRule(ctx, r); err != nil {
			t.Fatalf("SetRule(%+v): %v", r, err)
		}
	}
	pol := &Policy{Store: &st}
	cases := []struct {
		user, rel     string
		path, visible files.Level
		managed       bool
	}{
		{"alice", "", files.LevelView, files.LevelRead, true},
		{"alice", "Films", files.LevelRead, files.LevelRead, true},
		{"alice", "Films/4K/film.mkv", files.LevelRead, files.LevelRead, true},
		{"alice", "Documents", files.LevelView, files.LevelView, true},
		{"bob", "", files.LevelView, files.LevelWrite, true},
		{"bob", "Films/4K", files.LevelWrite, files.LevelWrite, true},
		{"bob", "Films/HD", files.LevelRead, files.LevelRead, true},
		{"carol", "Films", files.LevelNone, files.LevelNone, true}, // rules exist for the root but none names her
	}
	for _, c := range cases {
		d, err := pol.Decide(ctx, c.user, "/mnt/media", c.rel)
		if err != nil {
			t.Fatal(err)
		}
		if d.Path != c.path || d.Visible != c.visible || d.Managed != c.managed {
			t.Fatalf("%s on %q = %+v, want path=%v visible=%v managed=%v", c.user, c.rel, d, c.path, c.visible, c.managed)
		}
	}
}

// A root with no rule keeps the historical behaviour: managed is false and files.roots groups decide, so an existing
// installation is never locked out by the new layer.
func TestRootWithoutRulesIsNotManaged(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	pol := &Policy{Store: &st}
	d, err := pol.Decide(ctx, "alice", "/mnt/other", "")
	if err != nil {
		t.Fatal(err)
	}
	if d.Managed || d.Path != files.LevelNone || d.Visible != files.LevelNone {
		t.Fatalf("unmanaged root = %+v", d)
	}
}

func TestDeleteGroupDropsMembersAndRules(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	if _, err := st.CreateGroup(ctx, "amici", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.AddMember(ctx, "amici", "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRule(ctx, Rule{Root: "/mnt/a", SubjectKind: SubjectGroup, Subject: "amici", Level: files.LevelRead}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteGroup(ctx, "amici"); err != nil {
		t.Fatal(err)
	}
	rules, err := st.Rules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 0 {
		t.Fatalf("rules after deleting the group = %+v", rules)
	}
	groups, err := st.Groups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 0 {
		t.Fatalf("groups after delete = %+v", groups)
	}
	if err := st.DeleteGroup(ctx, "amici"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestValidation(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	for _, r := range []Rule{
		{Root: "relative", SubjectKind: SubjectUser, Subject: "alice", Level: files.LevelRead},
		{Root: "/mnt/a", Path: "../../etc", SubjectKind: SubjectUser, Subject: "alice", Level: files.LevelRead},
		{Root: "/mnt/a", SubjectKind: "team", Subject: "alice", Level: files.LevelRead},
		{Root: "/mnt/a", SubjectKind: SubjectUser, Subject: "Alice Smith", Level: files.LevelRead},
		{Root: "/mnt/a", SubjectKind: SubjectUser, Subject: "alice", Level: files.LevelNone},
	} {
		if _, err := st.SetRule(ctx, r); !errors.Is(err, ErrInvalid) {
			t.Fatalf("SetRule(%+v) = %v, want ErrInvalid", r, err)
		}
	}
	if _, err := st.CreateGroup(ctx, "Bad Name", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CreateGroup = %v", err)
	}
	if err := st.AddMember(ctx, "missing", "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("AddMember to a missing group = %v", err)
	}
}

// Write implies read implies view: a single rule with level write is enough to open and change a file.
func TestWriteImpliesRead(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	if _, err := st.SetRule(ctx, Rule{Root: "/mnt/a", Path: "Shared", SubjectKind: SubjectUser, Subject: "bob", Level: files.LevelWrite}); err != nil {
		t.Fatal(err)
	}
	pol := &Policy{Store: &st}
	d, err := pol.Decide(ctx, "bob", "/mnt/a", "Shared/file.txt")
	if err != nil {
		t.Fatal(err)
	}
	if d.Path != files.LevelWrite || d.Visible != files.LevelWrite || !d.Managed {
		t.Fatalf("decision = %+v", d)
	}
}
