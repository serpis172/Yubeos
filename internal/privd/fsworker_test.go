//go:build linux

package privd

import (
	"context"
	"errors"
	"os"
	"os/user"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

func TestFSWorkerRefusesRootAndUnknownAccounts(t *testing.T) {
	srv := NewServer(nil)
	NewFSWorker(nil, "/bin/true").Register(srv)
	caller := Direct{Server: srv, UID: 1000}
	ctx := context.Background()

	cases := []struct {
		name   string
		user   string
		params map[string]any
		code   string
	}{
		{"root is never allowed", "root", map[string]any{"user": "root"}, priv.CodeForbidden},
		{"unknown account", "yubeos-no-such-account", map[string]any{"user": "yubeos-no-such-account"}, priv.CodeNotFound},
		{"user is required", "", map[string]any{}, priv.CodeInvalidParams},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out any
			err := caller.Call(ctx, "fsworker.spawn", priv.Meta{}, tc.params, &out)
			var pe *priv.Error
			if !errors.As(err, &pe) {
				t.Fatalf("error = %v, want a priv error", err)
			}
			if pe.Code != tc.code {
				t.Fatalf("code = %v, want %v (%s)", pe.Code, tc.code, pe.Message)
			}
		})
	}
}

func TestFSWorkerRequiresAnExecutableBinary(t *testing.T) {
	srv := NewServer(nil)
	NewFSWorker(nil, "/nonexistent/yubeos-fsworker").Register(srv)
	caller := Direct{Server: srv, UID: 1000}
	// The binary check runs after the account checks, so use an account that exists and is not root.
	acct := currentTestAccount(t)
	var out any
	err := caller.Call(context.Background(), "fsworker.spawn", priv.Meta{}, map[string]any{"user": acct}, &out)
	var pe *priv.Error
	if !errors.As(err, &pe) {
		t.Fatalf("error = %v, want a priv error", err)
	}
	if pe.Code != priv.CodeUnavailable {
		t.Fatalf("code = %v (%s), want CodeUnavailable", pe.Code, pe.Message)
	}
}

// currentTestAccount returns a non-root account that exists on this host, or skips the test. Without root the helper
// can only spawn for its own uid, so the test must use the account it runs as.
func currentTestAccount(t *testing.T) string {
	t.Helper()
	if os.Geteuid() != 0 {
		if u, err := user.Current(); err == nil && u.Uid != "0" {
			return u.Username
		}
	}
	for _, name := range []string{"nobody", "daemon", "bin"} {
		if a, err := lookupAccount(name); err == nil && a.uid != 0 {
			return name
		}
	}
	t.Skip("no non-root account available to test the binary check")
	return ""
}
