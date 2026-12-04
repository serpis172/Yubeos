package shares

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Samba authenticates against its own password database, not /etc/shadow: a system user can use an SMB share only
// after an SMB password has been set for the account (docs/modules/storage.md §5). Accounts is that database.
type Accounts interface {
	SetPassword(ctx context.Context, user, password string) error
	HasPassword(ctx context.Context, user string) (bool, error)
}

// Password limits (the helper enforces the same ones).
const (
	MinPassword = 8
	MaxPassword = 128
)

// ValidatePassword checks an SMB password before it travels anywhere.
func ValidatePassword(pw string) error {
	if len(pw) < MinPassword || len(pw) > MaxPassword {
		return fmt.Errorf("%w: the password must be %d to %d characters", ErrInvalid, MinPassword, MaxPassword)
	}
	if strings.IndexFunc(pw, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return fmt.Errorf("%w: the password contains a control character", ErrInvalid)
	}
	return nil
}

// PrivAccounts keeps the entries through yubeos-priv (`smbpasswd`/`pdbedit` need root).
type PrivAccounts struct{ Caller priv.Caller }

func (p PrivAccounts) SetPassword(ctx context.Context, user, password string) error {
	err := p.Caller.Call(ctx, "samba.setpassword", priv.Meta{Actor: user}, map[string]string{"user": user, "password": password}, nil)
	var pe *priv.Error
	if errors.As(err, &pe) && pe.Code == priv.CodeInvalidParams {
		return fmt.Errorf("%w: %s", ErrInvalid, pe.Message) // e.g. not an ordinary account: the person can act on it
	}
	return err
}

func (p PrivAccounts) HasPassword(ctx context.Context, user string) (bool, error) {
	var out struct {
		Exists bool `json:"exists"`
	}
	if err := p.Caller.Call(ctx, "samba.userstatus", priv.Meta{Actor: user}, map[string]string{"user": user}, &out); err != nil {
		return false, err
	}
	return out.Exists, nil
}

// MemoryAccounts is the demo implementation: it only remembers who has a password.
type MemoryAccounts struct {
	mu  sync.Mutex
	set map[string]bool
}

func (m *MemoryAccounts) SetPassword(_ context.Context, user, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.set == nil {
		m.set = map[string]bool{}
	}
	m.set[user] = true
	return nil
}

func (m *MemoryAccounts) HasPassword(_ context.Context, user string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.set[user], nil
}
