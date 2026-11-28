package auth

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/netx"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) Now() time.Time          { return f.t }
func (f *fakeClock) Advance(d time.Duration) { f.t = f.t.Add(d) }

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "y.db"), db.Migrations(), quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := d.ExecContext(context.Background(), `INSERT INTO users_meta(username, uid, role, created_at) VALUES('alice',1001,'admin',0),('bob',1002,'user',0)`); err != nil {
		t.Fatal(err)
	}
	return d
}

func newTokens(t *testing.T) (*Tokens, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: time.UnixMilli(1_700_000_000_000)}
	return &Tokens{DB: openTestDB(t).DB, Clk: clk}, clk
}

func TestTokenLifecycle(t *testing.T) {
	tk, clk := newTokens(t)
	ctx := context.Background()
	secret, tok, err := tk.Create(ctx, "alice", []string{"admin", "files"}, "backup script", 24*time.Hour)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(secret) < 20 || secret[:4] != "ybt_" {
		t.Fatalf("unexpected secret format %q", secret)
	}
	if tok.Role != "admin" || len(tok.Scopes) != 2 || tok.Scopes[1] != "files" {
		t.Fatalf("token = %+v", tok)
	}

	p, err := tk.Authenticate(ctx, secret)
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if p.Username != "alice" || p.Token.ID != tok.ID || p.Token.Role != "admin" {
		t.Fatalf("principal = %+v", p)
	}

	list, err := tk.List(ctx, "alice")
	if err != nil || len(list) != 1 || list[0].ID != tok.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if other, _ := tk.List(ctx, "bob"); len(other) != 0 {
		t.Fatal("tokens must be scoped to their owner")
	}

	clk.Advance(25 * time.Hour)
	if _, err := tk.Authenticate(ctx, secret); err == nil {
		t.Fatal("expired token authenticated")
	}

	secret2, tok2, _ := tk.Create(ctx, "alice", nil, "second", time.Hour)
	if ok, _ := tk.Revoke(ctx, "bob", tok2.ID); ok {
		t.Fatal("a different user revoked the token")
	}
	if ok, _ := tk.Revoke(ctx, "alice", tok2.ID); !ok {
		t.Fatal("owner could not revoke")
	}
	if _, err := tk.Authenticate(ctx, secret2); err == nil {
		t.Fatal("revoked token authenticated")
	}
}

func TestTokenRejectsUnknownAndMalformed(t *testing.T) {
	tk, _ := newTokens(t)
	ctx := context.Background()
	for _, s := range []string{"", "nope", "ybt_", "ybt_short", "bogus_bogus_bogus_bogus_bogus"} {
		if _, err := tk.Authenticate(ctx, s); err == nil {
			t.Fatalf("%q authenticated", s)
		}
	}
	if _, _, err := tk.Create(ctx, "alice", nil, "", time.Hour); err == nil {
		t.Fatal("empty name accepted")
	}
	if _, _, err := tk.Create(ctx, "alice", nil, "x", time.Minute); err == nil {
		t.Fatal("one-minute token accepted")
	}
	if _, _, err := tk.Create(ctx, "alice", nil, "x", 900*24*time.Hour); err == nil {
		t.Fatal("over-long token accepted")
	}
	if _, _, err := tk.Create(ctx, "alice", []string{"root"}, "x", time.Hour); err == nil {
		t.Fatal("unknown scope accepted")
	}
	if _, tok, err := tk.Create(ctx, "alice", nil, "read only", time.Hour); err != nil || tok.Role != string(identity.User) || tok.Scopes[0] != "read" {
		t.Fatalf("default scopes = %+v, %v", tok, err)
	}
}

func TestGlobalCoolDown(t *testing.T) {
	d := openTestDB(t)
	clk := &fakeClock{t: time.UnixMilli(1_700_000_000_000)}
	th := NewThrottle(d, clk, ThrottleConfig{GlobalMaxFailures: 5, GlobalWindow: time.Minute})
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		if _, _, err := th.Failure(ctx, "u", "10.0.0.1", netx.Local, "bad-credentials"); err != nil {
			t.Fatal(err)
		}
	}
	if on, err := th.GlobalCoolDown(ctx); err != nil || on {
		t.Fatalf("cool-down too early: %v %v", on, err)
	}
	if _, _, err := th.Failure(ctx, "u", "10.0.0.2", netx.Local, "bad-credentials"); err != nil {
		t.Fatal(err)
	}
	if on, _ := th.GlobalCoolDown(ctx); !on {
		t.Fatal("cool-down not active at the limit")
	}
	clk.Advance(2 * time.Minute)
	if on, _ := th.GlobalCoolDown(ctx); on {
		t.Fatal("cool-down did not expire with the window")
	}
}
