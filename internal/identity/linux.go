package identity

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/serpis172/Yubeos/internal/linuxacct"
	"github.com/serpis172/Yubeos/internal/priv"
)

// linuxUserName matches what useradd accepts (the account service validates the same shape again, through
// linuxacct.ValidName): a Yubeos account name may contain dots, a Linux one may not.
var linuxUserName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// ValidLinuxName reports whether name can be handed to useradd.
func ValidLinuxName(name string) bool { return linuxUserName.MatchString(name) }

// LinuxUsers creates and maintains the Linux account behind a Yubeos account (docs/modules/access.md §6): Samba
// authenticates a Unix account and the terminal runs as one, so an account that lives only in Yubeos cannot use either
// until it has one. Creation, the group that follows the role, removal and listing go through yubeos-userd, the
// dedicated root service that owns account creation. admin picks the Yubeos group the account joins, so the role chosen
// in the form is the one its Linux identity has.
type LinuxUsers interface {
	Create(ctx context.Context, user string, admin bool) error
	SetRole(ctx context.Context, user string, admin bool) error
	Remove(ctx context.Context, user string) error
	// List names the accounts Yubeos created on this machine, so the page can offer an account that lost its row.
	List(ctx context.Context) ([]string, error)
}

// PrivLinuxUsers keeps the entries through yubeos-userd. An invalid name or an account that already exists comes back
// as ErrInvalid, because that is something the administrator can fix in the form.
type PrivLinuxUsers struct{ Caller priv.Caller }

func (p PrivLinuxUsers) Create(ctx context.Context, user string, admin bool) error {
	return p.call(ctx, "users.create", user, admin)
}

func (p PrivLinuxUsers) SetRole(ctx context.Context, user string, admin bool) error {
	return p.call(ctx, "users.setrole", user, admin)
}

func (p PrivLinuxUsers) Remove(ctx context.Context, user string) error {
	return p.call(ctx, "users.remove", user, false)
}

func (p PrivLinuxUsers) call(ctx context.Context, method, user string, admin bool) error {
	err := p.Caller.Call(ctx, method, priv.Meta{Actor: "web"}, map[string]any{"user": user, "admin": admin}, nil)
	var pe *priv.Error
	if errors.As(err, &pe) && pe.Code == priv.CodeInvalidParams {
		return fmt.Errorf("%w: %s", ErrInvalid, pe.Message)
	}
	return err
}

// List reads the managed home base: the daemon may read it (0755) without asking the account service.
func (p PrivLinuxUsers) List(_ context.Context) ([]string, error) {
	return linuxacct.List(linuxacct.HomeRoot)
}

// MemoryLinuxUsers is the --demo implementation: it remembers who was created and never fails, so the page's flow can
// be tried without root.
type MemoryLinuxUsers struct {
	created []string
}

func (m *MemoryLinuxUsers) Create(_ context.Context, user string, _ bool) error {
	m.created = append(m.created, user)
	return nil
}

func (m *MemoryLinuxUsers) SetRole(_ context.Context, _ string, _ bool) error { return nil }

func (m *MemoryLinuxUsers) Remove(_ context.Context, user string) error {
	m.created = slices.DeleteFunc(m.created, func(n string) bool { return n == user })
	return nil
}

func (m *MemoryLinuxUsers) List(_ context.Context) ([]string, error) {
	return slices.Clone(m.created), nil
}
