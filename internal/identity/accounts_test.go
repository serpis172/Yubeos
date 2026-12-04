package identity

import (
	"context"
	"testing"
)

// memAccounts is an in-memory AccountStore: the resolver's behaviour must not depend on SQLite.
type memAccounts struct{ rows map[string]Account }

func (m *memAccounts) Account(_ context.Context, username string) (Account, bool, error) {
	a, ok := m.rows[username]
	return a, ok, nil
}

func (m *memAccounts) Accounts(context.Context) ([]Account, error) {
	out := make([]Account, 0, len(m.rows))
	for _, a := range m.rows {
		out = append(out, a)
	}
	return out, nil
}

func (m *memAccounts) PutAccount(_ context.Context, a Account) (Account, error) {
	if m.rows == nil {
		m.rows = map[string]Account{}
	}
	if old, ok := m.rows[a.Username]; ok && a.PasswordHash == "" {
		a.PasswordHash = old.PasswordHash
	}
	m.rows[a.Username] = a
	return a, nil
}

func (m *memAccounts) SetPassword(_ context.Context, username, hash string) error {
	a, ok := m.rows[username]
	if !ok {
		return ErrAccountAbsent
	}
	a.PasswordHash = hash
	m.rows[username] = a
	return nil
}

func (m *memAccounts) RemoveAccount(_ context.Context, username string) error {
	if _, ok := m.rows[username]; !ok {
		return ErrAccountAbsent
	}
	delete(m.rows, username)
	return nil
}

// A Linux account is imported on first sight and the database is authoritative afterwards: a role change or a disable
// wins over what the OS says, and a disabled account keeps existing but loses its role.
func TestDBResolverImportsAndObeysTheDatabase(t *testing.T) {
	ctx := context.Background()
	st := &memAccounts{rows: map[string]Account{}}
	linuxBob := Info{Username: "bob", UID: 1001, Role: User, Enabled: true, Source: SourceLinux, LinuxUser: "bob"}
	d := &DB{Store: st, Fallback: Static{"bob": linuxBob}}

	info, ok := d.Lookup(ctx, "bob")
	if !ok || info.Role != User || info.Source != SourceLinux || info.LinuxUser != "bob" {
		t.Fatalf("first lookup = %+v ok=%v", info, ok)
	}
	if _, imported := st.rows["bob"]; !imported {
		t.Fatal("the Linux account was not imported")
	}

	st.rows["bob"] = Account{Username: "bob", UID: 1001, Role: Admin, Enabled: true, Source: SourceLinux, LinuxUser: "bob"}
	if info, _ := d.Lookup(ctx, "bob"); info.Role != Admin {
		t.Fatalf("the database role must win: %+v", info)
	}

	st.rows["bob"] = Account{Username: "bob", UID: 1001, Role: Admin, Enabled: false, Source: SourceLinux, LinuxUser: "bob"}
	if info, ok := d.Lookup(ctx, "bob"); !ok || info.Enabled || info.Role != "" {
		t.Fatalf("a disabled account must have no role: %+v ok=%v", info, ok)
	}

	// An account that exists nowhere is unknown, and an account with no role is not imported.
	if _, ok := d.Lookup(ctx, "nobody"); ok {
		t.Fatal("unknown account resolved")
	}
	d2 := &DB{Store: st, Fallback: Static{"carol": {Username: "carol", UID: 1002, Enabled: true, Source: SourceLinux}}}
	if info, ok := d2.Lookup(ctx, "carol"); !ok || info.Role != "" {
		t.Fatalf("carol = %+v ok=%v", info, ok)
	}
	if _, imported := st.rows["carol"]; imported {
		t.Fatal("an account without a role must not be imported: the role column has no empty value")
	}
}

// A Yubeos account needs no Linux account and keeps its own source across lookups.
func TestDBResolverYubeosAccount(t *testing.T) {
	ctx := context.Background()
	st := &memAccounts{rows: map[string]Account{"dora": {Username: "dora", Role: User, Enabled: true, Source: SourceYubeos, PasswordHash: "$argon2id$..."}}}
	d := &DB{Store: st, Fallback: Static{}}
	info, ok := d.Lookup(ctx, "dora")
	if !ok || info.Role != User || info.Source != SourceYubeos || info.LinuxUser != "" {
		t.Fatalf("dora = %+v ok=%v", info, ok)
	}
}

func TestValidUsername(t *testing.T) {
	for _, name := range []string{"pluto", "_svc", "a", "ann-marie", "a.b", "x_1"} {
		if !ValidUsername(name) {
			t.Fatalf("%q must be valid", name)
		}
	}
	for _, name := range []string{"", "Pluto", "-x", "1abc", "with space", "x/y", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		if ValidUsername(name) {
			t.Fatalf("%q must be refused", name)
		}
	}
}
