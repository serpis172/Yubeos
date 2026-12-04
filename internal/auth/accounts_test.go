package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/serpis172/Yubeos/internal/identity"
)

// memAccounts is an in-memory identity.AccountStore for the Yubeos-password paths.
type memAccounts struct{ rows map[string]identity.Account }

func (m *memAccounts) Account(_ context.Context, username string) (identity.Account, bool, error) {
	a, ok := m.rows[username]
	return a, ok, nil
}

func (m *memAccounts) Accounts(context.Context) ([]identity.Account, error) {
	out := make([]identity.Account, 0, len(m.rows))
	for _, a := range m.rows {
		out = append(out, a)
	}
	return out, nil
}

func (m *memAccounts) PutAccount(_ context.Context, a identity.Account) (identity.Account, error) {
	m.rows[a.Username] = a
	return a, nil
}

func (m *memAccounts) SetPassword(_ context.Context, username, hash string) error {
	a, ok := m.rows[username]
	if !ok {
		return identity.ErrAccountAbsent
	}
	a.PasswordHash = hash
	m.rows[username] = a
	return nil
}

func (m *memAccounts) RemoveAccount(_ context.Context, username string) error {
	delete(m.rows, username)
	return nil
}

// An account whose credentials live in Yubeos signs in against its argon2id hash without the helper's password check,
// changes its password here, and a wrong password is the same generic failure as anywhere else.
func TestYubeosAccountLoginAndPasswordChange(t *testing.T) {
	ctx := context.Background()
	const first, second = "dora-long-password", "another-long-password"
	hash, err := HashPassword(first)
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, "none", identity.Static{"dora": {Username: "dora", Role: identity.User, Enabled: true, Source: identity.SourceYubeos}})
	store := &memAccounts{rows: map[string]identity.Account{"dora": {Username: "dora", Role: identity.User, Enabled: true,
		Source: identity.SourceYubeos, PasswordHash: hash}}}
	e.svc.accounts = store

	res, err := e.svc.Login(ctx, "dora", first, local)
	if err != nil || res.Token == "" || res.Role != identity.User {
		t.Fatalf("login = %+v, %v", res, err)
	}
	if _, err := e.svc.Login(ctx, "dora", first+"!", remote); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("a wrong password must fail generically: %v", err)
	}

	a, err := e.svc.Authenticate(ctx, res.Token)
	if err != nil {
		t.Fatal(err)
	}
	if a.Source != identity.SourceYubeos || a.LinuxUser != "" {
		t.Fatalf("authenticated = %+v", a)
	}
	if err := e.svc.ChangePassword(ctx, a, first, second, local); err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(store.rows["dora"].PasswordHash, second) {
		t.Fatal("the new password was not stored")
	}
	if _, err := e.svc.Login(ctx, "dora", second, local); err != nil {
		t.Fatalf("login with the new password: %v", err)
	}
	// The old password no longer works.
	if _, err := e.svc.Login(ctx, "dora", first, local); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the old password still signs in: %v", err)
	}

	// Disabling the account removes its role, so no session and no login survives.
	e.svc.accounts = &memAccounts{rows: map[string]identity.Account{"dora": {Username: "dora", Role: identity.User,
		Enabled: false, Source: identity.SourceYubeos, PasswordHash: hash}}}
	e.svc.ident = identity.Static{"dora": {Username: "dora", Role: identity.User, Enabled: false, Source: identity.SourceYubeos}}
	if _, err := e.svc.Login(ctx, "dora", first, local); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("a disabled account signed in: %v", err)
	}
}
