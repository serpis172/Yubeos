package shares

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/priv"
)

type fakeCaller struct {
	err    error
	out    any
	method string
	params any
}

func (f *fakeCaller) Call(_ context.Context, method string, _ priv.Meta, params, result any) error {
	f.method, f.params = method, params
	if f.err != nil {
		return f.err
	}
	if f.out != nil && result != nil {
		raw, _ := json.Marshal(f.out)
		_ = json.Unmarshal(raw, result)
	}
	return nil
}

func TestValidatePassword(t *testing.T) {
	for _, bad := range []string{"", "short", strings.Repeat("a", MaxPassword+1), "goodpass\nword", "goodpass\x00word", "goodpass\x7fword"} {
		if err := ValidatePassword(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("password %q accepted: %v", bad, err)
		}
	}
	if err := ValidatePassword("long-enough-pw"); err != nil {
		t.Fatalf("valid password refused: %v", err)
	}
}

func TestPrivAndMemoryAccounts(t *testing.T) {
	ctx := context.Background()
	c := &fakeCaller{out: map[string]bool{"exists": true}}
	p := PrivAccounts{Caller: c}
	if err := p.SetPassword(ctx, "alice", "long-enough-pw"); err != nil || c.method != "samba.setpassword" {
		t.Fatalf("SetPassword = %v method=%q", err, c.method)
	}
	if ok, err := p.HasPassword(ctx, "alice"); err != nil || !ok || c.method != "samba.userstatus" {
		t.Fatalf("HasPassword = %v %v method=%q", ok, err, c.method)
	}
	c.err = priv.Errorf(priv.CodeInvalidParams, "not a system user")
	if err := p.SetPassword(ctx, "alice", "long-enough-pw"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid-params = %v, want ErrInvalid", err)
	}
	c.err = priv.ErrUnavailable
	if _, err := p.HasPassword(ctx, "alice"); !errors.Is(err, priv.ErrUnavailable) {
		t.Fatalf("HasPassword helper error = %v", err)
	}

	m := &MemoryAccounts{}
	if ok, _ := m.HasPassword(ctx, "alice"); ok {
		t.Fatal("no password set yet")
	}
	if err := m.SetPassword(ctx, "alice", "long-enough-pw"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.HasPassword(ctx, "alice"); !ok {
		t.Fatal("password not remembered")
	}
}

func TestServiceAccountsAndStore(t *testing.T) {
	ctx := context.Background()
	// No accounts wired: the page is told SMB passwords are unavailable.
	svc := &Service{}
	if err := svc.SetSMBPassword(ctx, "alice", "long-enough-pw"); !errors.Is(err, ErrNoAccounts) {
		t.Fatalf("SetSMBPassword without accounts = %v", err)
	}
	if _, err := svc.HasSMBPassword(ctx, "alice"); !errors.Is(err, ErrNoAccounts) {
		t.Fatalf("HasSMBPassword without accounts = %v", err)
	}
	if list, err := svc.List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("List without store = %v %v", list, err)
	}
	if _, err := svc.Save(ctx, share("media", "smb", "/mnt/tank/media")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Save without store = %v, want ErrInvalid", err)
	}
	if err := svc.Delete(ctx, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete without store = %v, want ErrNotFound", err)
	}

	svc = &Service{Store: &Mem{}, Applier: &MemoryApplier{}, Roots: []string{"/mnt/tank"}, Accounts: &MemoryAccounts{}}
	if err := svc.SetSMBPassword(ctx, "alice", "short"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("short SMB password = %v", err)
	}
	if err := svc.SetSMBPassword(ctx, "alice", "long-enough-pw"); err != nil {
		t.Fatal(err)
	}
	if ok, err := svc.HasSMBPassword(ctx, "alice"); err != nil || !ok {
		t.Fatalf("HasSMBPassword = %v %v", ok, err)
	}
	svc.SeedDemo(ctx)
	if list, _ := svc.List(ctx); len(list) != 1 || list[0].Name != "media" {
		t.Fatalf("SeedDemo list = %+v", list)
	}
	saved, err := svc.Save(ctx, share("docs", "smb", "/mnt/tank/docs"))
	if err != nil || saved.ID == "" {
		t.Fatalf("Save = %+v %v", saved, err)
	}
	if err := svc.Apply(ctx); err != nil {
		t.Fatalf("Apply = %v", err)
	}
	if st := svc.Status(ctx); len(st) != 2 || st[0].State != "in-sync" {
		t.Fatalf("Status = %+v", st)
	}
	if err := svc.Delete(ctx, saved.ID); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	svc.Applier = &MemoryApplier{Fail: errors.New("helper down")}
	if err := svc.Apply(ctx); err == nil {
		t.Fatal("Apply failure was swallowed")
	}
}

func TestStatusUnavailableBranches(t *testing.T) {
	ctx := context.Background()
	st := Status(ctx, nil, []Share{share("media", "smb", "/mnt/tank/media")})
	if len(st) != 2 || st[0].State != "unavailable" {
		t.Fatalf("nil applier = %+v", st)
	}
	failing := &failingApplier{err: errors.New("helper down")}
	st = Status(ctx, failing, []Share{share("media", "smb", "/mnt/tank/media")})
	if st[0].State != "unavailable" || !strings.Contains(st[0].Detail, "helper down") {
		t.Fatalf("failing applier = %+v", st)
	}
	if err := ApplyAll(ctx, nil, nil); err == nil {
		t.Fatal("ApplyAll without an applier must fail")
	}
}

type failingApplier struct{ err error }

func (f failingApplier) Apply(context.Context, string, string) error { return f.err }
func (f failingApplier) Current(context.Context, string) (string, error) {
	return "", f.err
}

func TestDBStoreLifecycle(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "y.db"), db.Migrations(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	st := DB{SQL: d.DB, Now: func() time.Time { return now }}

	first := share("media", "smb", "/mnt/tank/media")
	first.Comment = "Family"
	first.ValidUsers = []string{"alice"}
	first.GuestOK = false
	created, err := st.Put(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID != "shr_media" || created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("created = %+v", created)
	}
	list, err := st.List(ctx)
	if err != nil || len(list) != 1 || list[0].Name != "media" || len(list[0].ValidUsers) != 1 || list[0].ValidUsers[0] != "alice" {
		t.Fatalf("List = %+v %v", list, err)
	}
	// A second share with the same name (another id) is refused.
	dup := share("MEDIA", "smb", "/mnt/tank/other")
	dup.ID = "shr_other"
	if _, err := st.Put(ctx, dup); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate = %v, want ErrExists", err)
	}
	// Updating keeps the creation time and changes the fields.
	now = now.Add(time.Hour)
	created.Comment = "Updated"
	created.ReadOnly = false
	updated, err := st.Put(ctx, created)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.CreatedAt.Equal(time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)) || !updated.UpdatedAt.Equal(now) {
		t.Fatalf("timestamps = %+v", updated)
	}
	if list, _ := st.List(ctx); len(list) != 1 || list[0].Comment != "Updated" || list[0].ReadOnly {
		t.Fatalf("after update = %+v", list)
	}
	if err := st.Delete(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete = %v, want ErrNotFound", err)
	}
}

func TestPrivApplier(t *testing.T) {
	ctx := context.Background()
	c := &fakeCaller{out: map[string]string{"smb": "hash-smb", "nfs": "hash-nfs"}}
	p := PrivApplier{Caller: c, Roots: []string{"/mnt/tank"}}
	if err := p.Apply(ctx, "smb", "[media]\n"); err != nil || c.method != "shares.smb" {
		t.Fatalf("Apply = %v method=%q", err, c.method)
	}
	if got, err := p.Current(ctx, "smb"); err != nil || got != "hash-smb" || c.method != "shares.status" {
		t.Fatalf("Current smb = %q %v", got, err)
	}
	if got, err := p.Current(ctx, "nfs"); err != nil || got != "hash-nfs" {
		t.Fatalf("Current nfs = %q %v", got, err)
	}
	c.err = priv.ErrUnavailable
	if _, err := p.Current(ctx, "smb"); !errors.Is(err, priv.ErrUnavailable) {
		t.Fatalf("Current error = %v", err)
	}
}
