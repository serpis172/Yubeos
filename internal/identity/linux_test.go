package identity

import (
	"context"
	"errors"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

type fakeCaller struct {
	err    error
	method string
	params any
}

func (f *fakeCaller) Call(_ context.Context, method string, _ priv.Meta, params, _ any) error {
	f.method, f.params = method, params
	return f.err
}

// The account service is reached through its one method, and the failure an administrator can act on (a name useradd
// refuses, an account that already exists) is reported as ErrInvalid so the page can answer 422.
func TestPrivLinuxUsersCallsTheAccountService(t *testing.T) {
	c := &fakeCaller{}
	if err := (PrivLinuxUsers{Caller: c}).Create(context.Background(), "mario", true); err != nil {
		t.Fatal(err)
	}
	if c.method != "users.create" {
		t.Fatalf("method = %q", c.method)
	}
	// The role travels with the name: the service picks the Yubeos group from it.
	if p, ok := c.params.(map[string]any); !ok || p["user"] != "mario" || p["admin"] != true {
		t.Fatalf("params = %#v", c.params)
	}

	c.err = priv.Errorf(priv.CodeInvalidParams, "the Linux account %q already exists", "mario")
	err := PrivLinuxUsers{Caller: c}.Create(context.Background(), "mario", false)
	if !errors.Is(err, ErrInvalid) || err.Error() == "" {
		t.Fatalf("refusal = %v, want ErrInvalid carrying the helper's reason", err)
	}

	c.err = priv.ErrUnavailable
	if err := (PrivLinuxUsers{Caller: c}).Create(context.Background(), "mario", false); !errors.Is(err, priv.ErrUnavailable) {
		t.Fatalf("unreachable service = %v, want the helper error untouched", err)
	}
}
