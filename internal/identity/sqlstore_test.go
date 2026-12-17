package identity

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
)

func newSQLStore(t *testing.T) (SQLStore, *db.DB) {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "y.db"), db.Migrations(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return SQLStore{DB: d.DB}, d
}

func TestSQLStoreAccountLifecycle(t *testing.T) {
	ctx := context.Background()
	st, d := newSQLStore(t)

	if list, err := st.Accounts(ctx); err != nil || len(list) != 0 {
		t.Fatalf("empty accounts = %v, %v", list, err)
	}
	if _, ok, err := st.Account(ctx, "nobody"); ok || err != nil {
		t.Fatalf("missing account = %v, %v", ok, err)
	}

	created, err := st.PutAccount(ctx, Account{Username: "alice", UID: 1000, Role: Admin, Enabled: true, Source: SourceYubeos,
		PasswordHash: "$argon2id$hash"})
	if err != nil {
		t.Fatalf("PutAccount = %v", err)
	}
	if created.Username != "alice" || created.Role != Admin || !created.Enabled || created.Source != SourceYubeos || created.PasswordHash != "$argon2id$hash" {
		t.Fatalf("created = %+v", created)
	}
	got, ok, err := st.Account(ctx, "alice")
	if err != nil || !ok || got.UID != 1000 || got.Source != SourceYubeos {
		t.Fatalf("Account = %+v ok=%v err=%v", got, ok, err)
	}

	// A role change with an empty hash keeps the stored password.
	if _, err := st.PutAccount(ctx, Account{Username: "alice", UID: 1000, Role: User, Enabled: true, Source: SourceYubeos}); err != nil {
		t.Fatalf("update = %v", err)
	}
	got, _, _ = st.Account(ctx, "alice")
	if got.Role != User || got.PasswordHash != "$argon2id$hash" {
		t.Fatalf("after update = %+v", got)
	}

	// A Linux account keeps its mapping.
	if _, err := st.PutAccount(ctx, Account{Username: "bob", UID: 1001, Role: User, Enabled: true, Source: SourceLinux, LinuxUser: "bob"}); err != nil {
		t.Fatalf("linux account = %v", err)
	}
	list, err := st.Accounts(ctx)
	if err != nil || len(list) != 2 || list[0].Username != "alice" || list[1].LinuxUser != "bob" {
		t.Fatalf("Accounts = %+v %v", list, err)
	}

	if err := st.SetPassword(ctx, "alice", "$argon2id$new"); err != nil {
		t.Fatalf("SetPassword = %v", err)
	}
	if got, _, _ := st.Account(ctx, "alice"); got.PasswordHash != "$argon2id$new" {
		t.Fatalf("password not updated: %+v", got)
	}
	if err := st.SetPassword(ctx, "ghost", "x"); !errors.Is(err, ErrAccountAbsent) {
		t.Fatalf("SetPassword missing = %v, want ErrAccountAbsent", err)
	}
	if err := st.RemoveAccount(ctx, "bob"); err != nil {
		t.Fatalf("RemoveAccount = %v", err)
	}
	if err := st.RemoveAccount(ctx, "bob"); !errors.Is(err, ErrAccountAbsent) {
		t.Fatalf("RemoveAccount twice = %v, want ErrAccountAbsent", err)
	}
	if _, ok, _ := st.Account(ctx, "bob"); ok {
		t.Fatal("removed account still resolves")
	}

	// The account row is usable through the DB resolver with the stored source.
	r := &DB{Store: st}
	if info, ok := r.Lookup(ctx, "alice"); !ok || info.Role != User || info.Source != SourceYubeos {
		t.Fatalf("DB lookup = %+v ok=%v", info, ok)
	}
	if _, ok := r.Lookup(ctx, "bob"); ok {
		t.Fatal("removed account resolved through DB")
	}
	_ = d
}

func TestSQLStoreRejectsInvalidAccounts(t *testing.T) {
	ctx := context.Background()
	st, _ := newSQLStore(t)
	cases := []Account{
		{Username: "Bad Name", Role: Admin, Source: SourceLinux},
		{Username: "ok", Role: "root", Source: SourceLinux},
		{Username: "ok", Role: Admin, Source: "ldap"},
		{Username: "ok", Role: Admin, Source: SourceLinux, LinuxUser: "not a linux name"},
	}
	for i, a := range cases {
		if _, err := st.PutAccount(ctx, a); !errors.Is(err, ErrInvalid) {
			t.Errorf("case %d: err = %v, want ErrInvalid", i, err)
		}
	}
}

type failingStore struct{}

func (failingStore) Account(context.Context, string) (Account, bool, error) {
	return Account{}, false, errors.New("db down")
}
func (failingStore) Accounts(context.Context) ([]Account, error) { return nil, errors.New("db down") }
func (failingStore) PutAccount(context.Context, Account) (Account, error) {
	return Account{}, errors.New("db down")
}
func (failingStore) SetPassword(context.Context, string, string) error { return errors.New("db down") }
func (failingStore) RemoveAccount(context.Context, string) error       { return errors.New("db down") }

func TestDBResolverFailuresAndCachedDefaultClock(t *testing.T) {
	ctx := context.Background()
	// A nil wrapper, a nil store and a store error all fail closed: no role, no access.
	if _, ok := (&DB{}).Lookup(ctx, "alice"); ok {
		t.Fatal("nil DB resolved an account")
	}
	if _, ok := (&DB{Fallback: Static{"alice": {Username: "alice", Role: Admin}}}).Lookup(ctx, "alice"); ok {
		t.Fatal("DB without a store resolved an account")
	}
	if _, ok := (&DB{Store: failingStore{}, Fallback: Static{"alice": {Username: "alice", Role: Admin}}}).Lookup(ctx, "alice"); ok {
		t.Fatal("a store error must fail closed")
	}
	// Cached falls back to the real clock when none is configured.
	c := &Cached{Inner: Static{"alice": {Username: "alice", Role: User}}, TTL: time.Minute}
	if info, ok := c.Lookup(ctx, "alice"); !ok || info.Role != User {
		t.Fatalf("Cached with default clock = %+v ok=%v", info, ok)
	}
	// Small helpers used when classifying SQLite errors.
	if !isUnique(errors.New("UNIQUE constraint failed")) || !contains("abc", "bc") || contains("abc", "zz") {
		t.Fatal("SQLite uniqueness helpers are wrong")
	}
	if isUnique(nil) {
		t.Fatal("nil error is not a uniqueness violation")
	}
}

func TestValidLinuxName(t *testing.T) {
	for _, name := range []string{"alice", "_svc", "a-b", "a_1"} {
		if !ValidLinuxName(name) {
			t.Errorf("%q must be a valid Linux name", name)
		}
	}
	for _, name := range []string{"", "Alice", "-x", "a.b", "a b", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if ValidLinuxName(name) {
			t.Errorf("%q must be refused", name)
		}
	}
}

func TestLinuxUsersImplementations(t *testing.T) {
	ctx := context.Background()
	c := &fakeCaller{}
	p := PrivLinuxUsers{Caller: c}
	if err := p.SetRole(ctx, "mario", true); err != nil || c.method != "users.setrole" {
		t.Fatalf("SetRole = %v method=%q", err, c.method)
	}
	if err := p.Remove(ctx, "mario"); err != nil || c.method != "users.remove" {
		t.Fatalf("Remove = %v method=%q", err, c.method)
	}
	if _, err := p.List(ctx); err != nil {
		t.Fatalf("List = %v (the managed home base may be absent in a test host)", err)
	}

	m := &MemoryLinuxUsers{}
	if err := m.Create(ctx, "mario", true); err != nil {
		t.Fatal(err)
	}
	if err := m.Create(ctx, "luigi", false); err != nil {
		t.Fatal(err)
	}
	if err := m.SetRole(ctx, "mario", false); err != nil {
		t.Fatal(err)
	}
	list, err := m.List(ctx)
	if err != nil || len(list) != 2 || list[0] != "mario" {
		t.Fatalf("memory list = %v %v", list, err)
	}
	if err := m.Remove(ctx, "mario"); err != nil {
		t.Fatal(err)
	}
	if list, _ := m.List(ctx); len(list) != 1 || list[0] != "luigi" {
		t.Fatalf("after remove = %v", list)
	}
}
