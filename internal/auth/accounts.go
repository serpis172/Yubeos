package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/serpis172/Yubeos/internal/audit"
)

// Accounts whose credentials live in Yubeos (source "yubeos") are verified against an argon2id hash in the daemon
// database instead of the OS password. Everything else -- lockout, ban, audit, second factor, sessions -- is the same
// path as a Linux account (docs/AUTHENTICATION.md §9).

// checkYubeosPassword verifies pw against the stored hash. A missing account, a missing hash or a read error is a failed
// login, never a pass.
func (s *Service) checkYubeosPassword(ctx context.Context, user, pw string) bool {
	if s.accounts == nil {
		return false
	}
	acct, ok, err := s.accounts.Account(ctx, user)
	if err != nil {
		s.log.Warn("account lookup for login failed", "err", err)
		return false
	}
	return ok && acct.PasswordHash != "" && CheckPassword(acct.PasswordHash, pw)
}

// weakPasswordError turns the hashing policy error into the message the UI shows.
func weakPasswordError(err error) error {
	if errors.Is(err, ErrWeakPassword) {
		return &WeakPasswordError{Msg: strings.TrimPrefix(err.Error(), "auth: ")}
	}
	return err
}

// changeYubeosPassword is ChangePassword for an account whose password is stored here.
func (s *Service) changeYubeosPassword(ctx context.Context, a *Authenticated, current, next string, c Client) error {
	user := a.Session.Username
	if s.accounts == nil {
		return ErrPrivUnavailable
	}
	acct, ok, err := s.accounts.Account(ctx, user)
	if err != nil {
		return err
	}
	if !ok || acct.PasswordHash == "" || !CheckPassword(acct.PasswordHash, current) {
		_, _, _ = s.throttle.Failure(ctx, user, c.IP, c.Origin, "bad-current-password")
		s.failLog(user, c.IP, "bad-current-password")
		s.auditEv(ctx, c, user, a.Role, "auth.password.change", "", audit.Fail, nil)
		return ErrInvalidCredentials
	}
	hash, err := HashPassword(next)
	if err != nil {
		return weakPasswordError(err)
	}
	if err := s.accounts.SetPassword(ctx, user, hash); err != nil {
		return err
	}
	_ = s.throttle.Success(ctx, user, c.IP)
	_, _ = s.Sessions.RevokeUser(ctx, user, a.Session.SID)
	s.auditEv(ctx, c, user, a.Role, "auth.password.change", "", audit.OK, nil)
	_ = s.RevokeAllDevices(ctx, user, "password-changed")
	return nil
}
