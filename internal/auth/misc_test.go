package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/netx"
	"github.com/serpis172/Yubeos/internal/priv"
)

func TestErrorStringsAndPrivMapping(t *testing.T) {
	if got := (&LockedError{Until: time.Unix(1, 0)}).Error(); !strings.Contains(got, "locked") {
		t.Errorf("LockedError: %q", got)
	}
	if got := (&BannedError{Until: time.Unix(1, 0)}).Error(); !strings.Contains(got, "banned") {
		t.Errorf("BannedError: %q", got)
	}
	if got := (&WeakPasswordError{Msg: "too short"}).Error(); got != "too short" {
		t.Errorf("WeakPasswordError: %q", got)
	}
	if got := (Token{ID: "id1", Name: "laptop"}).String(); got != "Token(id1, laptop)" {
		t.Errorf("Token.String: %q", got)
	}

	cases := []struct {
		in   error
		want error
	}{
		{nil, nil},
		{priv.Errorf(priv.CodeUnavailable, "down"), ErrPrivUnavailable},
		{priv.Errorf(priv.CodeTimeout, "slow"), ErrPrivUnavailable},
		{priv.Errorf(priv.CodeInvalidToken, "bad"), ErrInvalidSetupToken},
		{priv.Errorf(priv.CodeForbidden, "no"), ErrInvalidCredentials},
	}
	for _, tc := range cases {
		if got := mapPrivErr(tc.in); !errors.Is(got, tc.want) {
			t.Errorf("mapPrivErr(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
	var we *WeakPasswordError
	if got := mapPrivErr(priv.Errorf(priv.CodeWeakPassword, "too short")); !errors.As(got, &we) || we.Msg != "too short" {
		t.Errorf("weak password mapping: %v", got)
	}
	other := errors.New("other")
	if mapPrivErr(other) != other {
		t.Error("an unknown error must pass through")
	}
	if got := sanitizeLog("Bob=Smith\n"); got != "bob?smith" {
		t.Errorf("sanitizeLog: %q", got)
	}
}

func TestLogoutAndHealthCounters(t *testing.T) {
	ctx := context.Background()
	e := newEnvCfg(t, Config{Require2FA: "none", TrustedDeviceDays: 30}, idents())
	e.enrol(t, "alice", pw)
	if _, err := e.svc.Login(ctx, "alice", pw, local); err != nil {
		t.Fatal(err)
	}
	e.enrol(t, "bob", pw)
	r, err := e.svc.Login(ctx, "bob", pw, local)
	if err != nil {
		t.Fatal(err)
	}
	a, err := e.svc.Authenticate(ctx, r.Token)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Logout(ctx, a, r.Token, local)
	if _, err := e.svc.Authenticate(ctx, r.Token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("logout must revoke the session: %v", err)
	}

	// failures are grouped by address; lockouts by account
	e.clk.Advance(time.Second) // the failure streak starts after the successful login
	for i := 0; i < 10; i++ {
		_, _ = e.svc.Login(ctx, "bob", "wrong-password", local)
	}
	fails, err := e.svc.RecentAuthFailures(ctx, 0)
	if err != nil || len(fails) == 0 || fails[0].IP != local.IP || fails[0].Count < 10 {
		t.Fatalf("recent failures: %v %+v", err, fails)
	}
	locks, err := e.svc.RecentLockouts(ctx, 0)
	if err != nil || len(locks) != 1 || locks[0].User != "bob" || locks[0].Count < 1 {
		t.Fatalf("recent lockouts: %v %+v", err, locks)
	}

	// trusted devices created in the window
	_, _, _ = e.svc.createDevice(ctx, "bob", identity.User, waClient)
	_, _, _ = e.svc.createDevice(ctx, "bob", identity.User, waClient)
	_, _, _ = e.svc.createDevice(ctx, "alice", identity.Admin, waClient)
	devs, err := e.svc.RecentNewDevices(ctx, 0)
	if err != nil || len(devs) != 2 || devs[0].User != "bob" || devs[0].Count != 2 || devs[1].Count != 1 {
		t.Fatalf("recent devices: %v %+v", err, devs)
	}
	// nil-safe on a bare service
	empty := &Service{}
	if d, _ := empty.RecentNewDevices(ctx, time.Hour); d != nil {
		t.Fatalf("bare service devices: %+v", d)
	}
	if l, _ := empty.RecentLockouts(ctx, time.Hour); l != nil {
		t.Fatalf("bare service lockouts: %+v", l)
	}
	if f, _ := empty.RecentAuthFailures(ctx, time.Hour); f != nil {
		t.Fatalf("bare service failures: %+v", f)
	}
	if empty.InGlobalCoolDown(ctx) {
		t.Fatal("no throttle means no cool-down")
	}
}

func TestGlobalCoolDownAndPurge(t *testing.T) {
	ctx := context.Background()
	e := newEnvCfg(t, Config{Require2FA: "none"}, idents())
	e.enrol(t, "bob", pw)
	if e.svc.InGlobalCoolDown(ctx) {
		t.Fatal("fresh database cannot be in cool-down")
	}
	for i := 0; i < 100; i++ {
		_, _, _ = e.svc.throttle.Failure(ctx, "u"+string(rune('a'+i%26))+string(rune('a'+i/26)), "203.0.113.77", netx.Remote, "guess")
	}
	if !e.svc.InGlobalCoolDown(ctx) {
		t.Fatal("100 failures in the window must trigger the cool-down")
	}

	// epoch bookkeeping and expiry cleanup
	r, _ := e.svc.Login(ctx, "bob", pw, local)
	if _, err := e.svc.Authenticate(ctx, r.Token); err != nil {
		t.Fatal(err)
	}
	if len(e.svc.epochCheck) == 0 {
		t.Fatal("authenticate must record the epoch check")
	}
	e.clk.Advance(31 * 24 * time.Hour)
	if err := e.svc.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if len(e.svc.epochCheck) != 0 {
		t.Fatalf("purge must forget old epoch checks: %+v", e.svc.epochCheck)
	}
	if _, err := e.svc.Authenticate(ctx, r.Token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("purge must remove expired sessions: %v", err)
	}
	// failures are gone after the purge window
	if fails, _ := e.svc.RecentAuthFailures(ctx, time.Hour); len(fails) != 0 {
		t.Fatalf("old failures must be purged: %+v", fails)
	}
}

func TestSessionStoreHelpers(t *testing.T) {
	ctx := context.Background()
	e := newEnvCfg(t, Config{Require2FA: "none"}, idents())
	e.enrol(t, "bob", pw)
	if _, err := e.svc.Login(ctx, "bob", pw, local); err != nil {
		t.Fatal(err)
	}
	devID := "dev-1"
	if _, err := e.svc.Sessions.db.ExecContext(ctx, `INSERT INTO trusted_devices(id, username, token_hash, label, ua_family, ua_major, os_family, created_at, last_used_at, last_ip, last_2fa_at, expires_at) VALUES(?,?,?,?,?,0,?,?,?,?,?,?)`,
		devID, "bob", []byte("hash"), "test", "Other", "Other", e.clk.Now().UnixMilli(), e.clk.Now().UnixMilli(), local.IP, e.clk.Now().UnixMilli(), e.clk.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	tok, sess, err := e.svc.Sessions.Create(ctx, CreateParams{Username: "bob", UID: 1001, Role: identity.User, Origin: netx.Local,
		Factors: []string{"password"}, CredEpoch: 1, DeviceID: devID})
	if err != nil {
		t.Fatal(err)
	}
	until := e.clk.Now().Add(5 * time.Minute)
	if err := e.svc.Sessions.SetReauth(ctx, sess.SID, until); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Sessions.SetEpoch(ctx, sess.SID, 7); err != nil {
		t.Fatal(err)
	}
	got, _, err := e.svc.Sessions.Lookup(ctx, tok)
	if err != nil || !got.ReauthUntil.Equal(until) || got.CredEpoch != 7 || got.DeviceID != devID {
		t.Fatalf("lookup: %v %+v", err, got)
	}
	if err := e.svc.Sessions.ClearEnrollment(ctx, sess.SID, "totp"); err != nil {
		t.Fatal(err)
	}
	// a second call with the same factor must not add it twice
	if err := e.svc.Sessions.ClearEnrollment(ctx, sess.SID, "totp"); err != nil {
		t.Fatal(err)
	}
	got, _, _ = e.svc.Sessions.Lookup(ctx, tok)
	if strings.Join(got.Factors, "+") != "password+totp" || got.EnrollmentRequired {
		t.Fatalf("after clear-enrolment: %+v", got)
	}
	if err := e.svc.Sessions.ClearEnrollment(ctx, "no-such-sid", "totp"); err == nil {
		t.Fatal("unknown session must fail")
	}
	if err := e.svc.Sessions.RevokeByDevice(ctx, devID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Sessions.Lookup(ctx, tok); !errors.Is(err, ErrNoSession) {
		t.Fatalf("revoke by device: %v", err)
	}
	tok2, _, _ := e.svc.Sessions.Create(ctx, CreateParams{Username: "bob", UID: 1001, Role: identity.User, Origin: netx.Local, CredEpoch: 1})
	if err := e.svc.Sessions.Revoke(ctx, tok2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.Sessions.Lookup(ctx, tok2); !errors.Is(err, ErrNoSession) {
		t.Fatalf("revoke: %v", err)
	}
}

func TestWeakPasswordAndMissingAccountStore(t *testing.T) {
	ctx := context.Background()
	e := newEnvCfg(t, Config{Require2FA: "none"}, idents())
	e.enrol(t, "bob", pw)
	r, _ := e.svc.Login(ctx, "bob", pw, local)
	a, _ := e.svc.Authenticate(ctx, r.Token)

	// weak new password: the policy message reaches the caller
	if err := e.svc.ChangePassword(ctx, a, pw, "short", local); err == nil {
		t.Fatal("short password accepted")
	} else {
		var we *WeakPasswordError
		if !errors.As(err, &we) || we.Msg == "" {
			t.Fatalf("want WeakPasswordError with a message, got %T %v", err, err)
		}
	}
	_ = weakPasswordError(ErrWeakPassword)

	// Yubeos account without a store behind it: login fails, password change is unavailable
	e.svc.ident = identity.Static{"dora": {Username: "dora", UID: 1002, Role: identity.User, Enabled: true, Source: identity.SourceYubeos}}
	if _, err := e.svc.Login(ctx, "dora", "whatever-long-password", local); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("login without a store: %v", err)
	}
	da := &Authenticated{Session: Session{Username: "dora"}, Role: identity.User, Source: identity.SourceYubeos}
	if err := e.svc.ChangePassword(ctx, da, "current-long-password", "another-long-password", local); !errors.Is(err, ErrPrivUnavailable) {
		t.Fatalf("change without a store: %v", err)
	}

	// and with a store: wrong current password and weak new password
	e.svc.accounts = &memAccounts{rows: map[string]identity.Account{"dora": {Username: "dora", Role: identity.User, Enabled: true, Source: identity.SourceYubeos}}}
	if _, err := e.svc.Login(ctx, "dora", "whatever-long-password", local); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("account without a hash must not sign in: %v", err)
	}
	hash, err := HashPassword("current-long-password")
	if err != nil {
		t.Fatal(err)
	}
	e.svc.accounts.(*memAccounts).rows["dora"] = identity.Account{Username: "dora", Role: identity.User, Enabled: true, Source: identity.SourceYubeos, PasswordHash: hash}
	if err := e.svc.ChangePassword(ctx, da, "wrong-current-password", "another-long-password", local); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong current: %v", err)
	}
	if err := e.svc.ChangePassword(ctx, da, "current-long-password", "short", local); err == nil {
		t.Fatal("weak new password accepted")
	}
}
