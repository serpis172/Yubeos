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

// A denied module and a known tag remove a panel from the role default; the administrator keeps everything and the
// unknown tags are stored but change nothing.
func TestModuleDenialsAndTags(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	if _, err := st.CreateGroup(ctx, "amici", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.AddMember(ctx, "amici", "bob"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetDenials(ctx, SubjectGroup, "amici", []string{"vms", "access"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTags(ctx, SubjectUser, "bob", []string{"noTerminal", "noPool1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetDenials(ctx, SubjectUser, "bob", []string{"disks"}); err != nil {
		t.Fatal(err)
	}
	pol := &Policy{Store: &st}
	got := pol.ModulesFor(ctx, "bob", "user")
	banned := map[string]bool{"vms": true, "access": true, "terminal": true, "disks": true}
	for _, m := range got.Allowed {
		if banned[m] {
			t.Fatalf("bob may use %q: %+v", m, got)
		}
	}
	for _, want := range []string{"files", "repopapers", "sharing", "dashboard"} {
		found := false
		for _, m := range got.Allowed {
			if m == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("bob lost %q: %+v", want, got)
		}
	}
	if len(got.Tags) != 2 || !containsString(got.Tags, "noTerminal") || !containsString(got.Tags, "noPool1") {
		t.Fatalf("tags = %v", got.Tags)
	}
	// The role is never filtered: an administrator keeps every panel whatever the rules say.
	if admin := pol.ModulesFor(ctx, "alice", "admin"); len(admin.Allowed) != len(Modules) {
		t.Fatalf("admin modules = %v", admin.Allowed)
	}
	// An account with nothing denied keeps the default set.
	carol := pol.ModulesFor(ctx, "carol", "user")
	if len(carol.Allowed) != len(DefaultModules()) {
		t.Fatalf("carol modules = %v", carol.Allowed)
	}
	// Clearing the denials restores the default.
	if err := st.SetDenials(ctx, SubjectUser, "bob", nil); err != nil {
		t.Fatal(err)
	}
	pol.Invalidate()
	// The group still denies vms and the tag still denies terminal (access is not in the default set to begin with).
	if n := len(pol.ModulesFor(ctx, "bob", "user").Allowed); n != len(DefaultModules())-2 {
		t.Fatalf("after clearing the user denial bob has %d modules", n)
	}
}

// A noPool<name> tag hides that pool from the account and from its groups' members; the administrator keeps every pool
// and a tag that does not name a pool changes nothing.
func TestPoolTags(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	if _, err := st.CreateGroup(ctx, "amici", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.AddMember(ctx, "amici", "bob"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTags(ctx, SubjectGroup, "amici", []string{"noPool2"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTags(ctx, SubjectUser, "bob", []string{"noPool:backup", "noVm"}); err != nil {
		t.Fatal(err)
	}
	pol := &Policy{Store: &st}
	cases := []struct {
		user, role, pool string
		want             bool
	}{
		{"bob", "user", "1", false},
		{"bob", "user", "2", true},      // the group's tag
		{"bob", "user", "BACKUP", true}, // noPool:<name>, case-insensitive
		{"bob", "admin", "2", false},    // the administrator keeps every pool
		{"alice", "user", "2", false},   // not a member
	}
	for _, c := range cases {
		if got := pol.PoolHidden(ctx, c.user, c.role, c.pool); got != c.want {
			t.Fatalf("PoolHidden(%s,%s,%s) = %v, want %v", c.user, c.role, c.pool, got, c.want)
		}
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestModuleValidation(t *testing.T) {
	ctx := context.Background()
	st := newStore(t)
	if err := st.SetDenials(ctx, SubjectUser, "alice", []string{"nope"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown module: %v", err)
	}
	if err := st.SetDenials(ctx, SubjectGroup, "missing", []string{"vms"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing group: %v", err)
	}
	if err := st.SetTags(ctx, SubjectUser, "alice", []string{"no vm"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid tag: %v", err)
	}
	if err := st.SetTags(ctx, SubjectUser, "alice", []string{"noVm", "novm"}); err != nil {
		t.Fatal(err)
	}
	tags, err := st.Tags(ctx)
	if err != nil || len(tags) != 1 || len(tags[0].Tags) != 1 {
		t.Fatalf("tags = %+v, %v", tags, err)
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
