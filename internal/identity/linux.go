package identity

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/serpis172/Yubeos/internal/priv"
)

// linuxUserName matches what useradd accepts (the account service validates the same shape again, through
// linuxacct.ValidName): a Yubeos account name may contain dots, a Linux one may not.
var linuxUserName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// ValidLinuxName reports whether name can be handed to useradd.
func ValidLinuxName(name string) bool { return linuxUserName.MatchString(name) }

// LinuxUsers creates the Linux account behind a Yubeos account (docs/modules/access.md §6): Samba authenticates a Unix
// account and the terminal runs as one, so an account that lives only in Yubeos cannot use either until it has one.
// The call goes to yubeos-userd, the dedicated root service that owns account creation. admin picks the Yubeos group
// the account joins, so the role chosen in the form is the one its Linux identity has.
type LinuxUsers interface {
	Create(ctx context.Context, user string, admin bool) error
}

// PrivLinuxUsers keeps the entries through yubeos-userd. An invalid name or an account that already exists comes back
// as ErrInvalid, because that is something the administrator can fix in the form.
type PrivLinuxUsers struct{ Caller priv.Caller }

func (p PrivLinuxUsers) Create(ctx context.Context, user string, admin bool) error {
	err := p.Caller.Call(ctx, "users.create", priv.Meta{Actor: "web"}, map[string]any{"user": user, "admin": admin}, nil)
	var pe *priv.Error
	if errors.As(err, &pe) && pe.Code == priv.CodeInvalidParams {
		return fmt.Errorf("%w: %s", ErrInvalid, pe.Message)
	}
	return err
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
