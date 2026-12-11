package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/netx"
	"github.com/serpis172/Yubeos/internal/priv"
)

// failingEpoch is the helper seen from the daemon while it is down: every call works except the credential-epoch
// lookup, which is the one that keeps a session honest (TD-023).
type failingEpoch struct{ inner priv.Caller }

func (f failingEpoch) Call(ctx context.Context, method string, meta priv.Meta, params, result any) error {
	if method == "auth.epoch.get" {
		return priv.ErrUnavailable
	}
	return f.inner.Call(ctx, method, meta, params, result)
}

func newSession(t *testing.T, e *env, origin netx.Origin) string {
	t.Helper()
	tok, _, err := e.svc.Sessions.Create(context.Background(), CreateParams{
		Username: "bob", UID: 1001, Role: identity.User, IP: "198.51.100.7", UserAgent: "test",
		Origin: origin, Factors: []string{"password"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// TestEpochCheckFailsClosedForRemoteSession: when the helper cannot be reached, a session whose origin is remote is
// revoked and refused instead of being trusted until the helper returns (TD-023).
func TestEpochCheckFailsClosedForRemoteSession(t *testing.T) {
	e := newEnv(t, "none", idents())
	e.enrol(t, "bob", pw)
	tok := newSession(t, e, netx.Remote)

	e.svc.priv = failingEpoch{inner: e.svc.priv}
	if _, err := e.svc.Authenticate(context.Background(), tok); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a remote session must be refused when the epoch check fails, got %v", err)
	}
	if _, _, err := e.svc.Sessions.Lookup(context.Background(), tok); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the refused remote session must be revoked, got %v", err)
	}
}

// TestEpochCheckStaysFailOpenForLocalSession: someone at the machine keeps their session when the helper restarts.
func TestEpochCheckStaysFailOpenForLocalSession(t *testing.T) {
	e := newEnv(t, "none", idents())
	e.enrol(t, "bob", pw)
	tok := newSession(t, e, netx.Local)

	e.svc.priv = failingEpoch{inner: e.svc.priv}
	a, err := e.svc.Authenticate(context.Background(), tok)
	if err != nil {
		t.Fatalf("a local session must survive an unreachable helper, got %v", err)
	}
	if a.Role != identity.User {
		t.Fatalf("unexpected role %q", a.Role)
	}
}
