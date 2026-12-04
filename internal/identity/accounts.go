package identity

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
)

// Source says where an account's credentials live.
type Source string

const (
	// SourceLinux: the password is checked by the privileged helper against the OS account, and the account must exist
	// there for the terminal and SMB to work.
	SourceLinux Source = "linux"
	// SourceYubeos: the password is an argon2id hash in the daemon database; no Linux account is needed to sign in and
	// use Yubeos, and the terminal stays unavailable until a Linux account is mapped.
	SourceYubeos Source = "yubeos"
)

// Errors returned by the account store.
var (
	ErrInvalid       = errors.New("identity: invalid account")
	ErrAccountExists = errors.New("identity: account already exists")
	ErrAccountAbsent = errors.New("identity: account does not exist")
)

// userName matches the Yubeos account names used across the API and the access model.
var userName = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}$`)

// ValidUsername reports whether name can be a Yubeos account name.
func ValidUsername(name string) bool { return userName.MatchString(name) }

// Account is the Yubeos record of one account.
type Account struct {
	Username     string `json:"username"`
	UID          uint32 `json:"-"`    // the Linux uid when there is one, 0 otherwise
	Role         Role   `json:"role"` // admin | user
	Enabled      bool   `json:"enabled"`
	Source       Source `json:"source"`
	LinuxUser    string `json:"linuxUser,omitempty"` // the Linux account behind it (terminal, SMB), if any
	PasswordHash string `json:"-"`                   // argon2id PHC string, yubeos accounts only
	Has2FA       bool   `json:"has2fa"`
	LastLoginAt  int64  `json:"lastLoginAt,omitempty"` // Unix milliseconds, 0 = never
}

func (a Account) info() Info {
	if !a.Enabled {
		return Info{Username: a.Username, UID: a.UID, Enabled: false, Source: a.Source, LinuxUser: a.LinuxUser}
	}
	return Info{Username: a.Username, UID: a.UID, Role: a.Role, Enabled: true, Source: a.Source, LinuxUser: a.LinuxUser}
}

// AccountStore persists Yubeos accounts.
type AccountStore interface {
	Account(ctx context.Context, username string) (Account, bool, error)
	Accounts(ctx context.Context) ([]Account, error)
	PutAccount(ctx context.Context, a Account) (Account, error)
	SetPassword(ctx context.Context, username, hash string) error
	RemoveAccount(ctx context.Context, username string) error
}

// DB resolves an account from the daemon database first and falls back to Linux. An account that exists in the database
// is authoritative: its role, its enable switch and its credentials win, so an administrator can promote, demote or
// disable an account without touching the machine. An unknown account is looked up in the OS and imported on first
// sight, which is what keeps installations that predate the table — and accounts created with `yubeosctl user add` —
// working unchanged. A database error fails closed: no role means no access.
type DB struct {
	Store    AccountStore
	Fallback Resolver
}

func (d *DB) Lookup(ctx context.Context, username string) (Info, bool) {
	if d == nil || d.Store == nil {
		return Info{}, false
	}
	acct, ok, err := d.Store.Account(ctx, username)
	if err != nil {
		return Info{}, false
	}
	if ok {
		return acct.info(), true
	}
	if d.Fallback == nil {
		return Info{}, false
	}
	info, exists := d.Fallback.Lookup(ctx, username)
	if !exists {
		return Info{}, false
	}
	if info.Role != "" {
		// Import: a Linux account that may already use Yubeos becomes a row the page can manage. A failure here is not
		// fatal -- the login still works, the row is retried on the next one.
		_, _ = d.Store.PutAccount(ctx, Account{Username: info.Username, UID: info.UID, Role: info.Role, Enabled: true,
			Source: SourceLinux, LinuxUser: info.Username})
	}
	return info, true
}

// SQLStore is the SQLite-backed AccountStore (table users_meta).
type SQLStore struct{ DB *sql.DB }

func (s SQLStore) Account(ctx context.Context, username string) (Account, bool, error) {
	var a Account
	var uid, enabled, has2fa int
	var lastLogin int64
	var role, source string
	var linuxUser, hash sql.NullString
	err := s.DB.QueryRowContext(ctx,
		`SELECT username, uid, role, enabled, source, linux_user, password_hash, has_2fa, COALESCE(last_login_at,0) FROM users_meta WHERE username=?`, username).
		Scan(&a.Username, &uid, &role, &enabled, &source, &linuxUser, &hash, &has2fa, &lastLogin)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, err
	}
	a.UID = uint32(uid) // #nosec G115 -- uid comes from the OS and is far below 2^32
	a.Role = Role(role)
	a.Enabled = enabled == 1
	a.Source = Source(source)
	a.LinuxUser = linuxUser.String
	a.PasswordHash = hash.String
	a.Has2FA = has2fa == 1
	a.LastLoginAt = lastLogin
	return a, true, nil
}

func (s SQLStore) Accounts(ctx context.Context) ([]Account, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT username, uid, role, enabled, source, linux_user, password_hash, has_2fa, COALESCE(last_login_at,0) FROM users_meta ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		var a Account
		var uid, enabled, has2fa int
		var lastLogin int64
		var role, source string
		var linuxUser, hash sql.NullString
		if err := rows.Scan(&a.Username, &uid, &role, &enabled, &source, &linuxUser, &hash, &has2fa, &lastLogin); err != nil {
			return nil, err
		}
		a.UID = uint32(uid) // #nosec G115 -- see Account
		a.Role = Role(role)
		a.Enabled = enabled == 1
		a.Source = Source(source)
		a.LinuxUser = linuxUser.String
		a.PasswordHash = hash.String
		a.Has2FA = has2fa == 1
		a.LastLoginAt = lastLogin
		out = append(out, a)
	}
	return out, rows.Err()
}

// PutAccount inserts or updates an account. An empty PasswordHash keeps the stored one, so a role change never wipes a
// password.
func (s SQLStore) PutAccount(ctx context.Context, a Account) (Account, error) {
	if !ValidUsername(a.Username) {
		return Account{}, fmt.Errorf("%w: an account name is 1..32 characters: lowercase letters, digits, '.', '-' or '_', starting with a letter or '_'", ErrInvalid)
	}
	if a.Role != Admin && a.Role != User {
		return Account{}, fmt.Errorf("%w: the role must be admin or user", ErrInvalid)
	}
	if a.Source != SourceLinux && a.Source != SourceYubeos {
		return Account{}, fmt.Errorf("%w: unknown source %q", ErrInvalid, a.Source)
	}
	if a.LinuxUser != "" && !ValidUsername(a.LinuxUser) {
		return Account{}, fmt.Errorf("%w: %q is not a valid Linux account name", ErrInvalid, a.LinuxUser)
	}
	enabled := 0
	if a.Enabled {
		enabled = 1
	}
	var linuxUser, hash any
	if a.LinuxUser != "" {
		linuxUser = a.LinuxUser
	}
	if a.PasswordHash != "" {
		hash = a.PasswordHash
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO users_meta(username, uid, role, enabled, source, linux_user, password_hash, created_at)
		VALUES(?,?,?,?,?,?,?,strftime('%s','now'))
		ON CONFLICT(username) DO UPDATE SET role=excluded.role, enabled=excluded.enabled, source=excluded.source,
			linux_user=excluded.linux_user, password_hash=COALESCE(excluded.password_hash, users_meta.password_hash)`,
		a.Username, int64(a.UID), string(a.Role), enabled, string(a.Source), linuxUser, hash)
	if err != nil {
		if isUnique(err) {
			return Account{}, fmt.Errorf("%w: %q already exists", ErrAccountExists, a.Username)
		}
		return Account{}, err
	}
	got, _, err := s.Account(ctx, a.Username)
	return got, err
}

// SetPassword stores a new argon2id hash for an account.
func (s SQLStore) SetPassword(ctx context.Context, username, hash string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE users_meta SET password_hash=? WHERE username=?`, hash, username)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %q", ErrAccountAbsent, username)
	}
	return nil
}

// RemoveAccount deletes the account; sessions, trusted devices, passkeys and preferences go with it (ON DELETE CASCADE).
func (s SQLStore) RemoveAccount(ctx context.Context, username string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM users_meta WHERE username=?`, username)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %q", ErrAccountAbsent, username)
	}
	return nil
}

func isUnique(err error) bool {
	return err != nil && (contains(err.Error(), "UNIQUE") || contains(err.Error(), "constraint failed"))
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
