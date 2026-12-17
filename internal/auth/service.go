package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/serpis172/Yubeos/internal/audit"
	"github.com/serpis172/Yubeos/internal/clock"
	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/netx"
	"github.com/serpis172/Yubeos/internal/priv"
)

// Errors returned by the service; the HTTP layer maps them to problem types.
var (
	ErrInvalidCredentials      = errors.New("auth: invalid credentials")
	ErrEnrollmentRequiredLocal = errors.New("auth: second factor required but not enrolled; enrol from a local network")
	ErrSecondFactorUnavailable = errors.New("auth: second-factor verification is not available in this build")
	ErrPrivUnavailable         = errors.New("auth: privileged helper unavailable")
	ErrNotLocal                = errors.New("auth: this action is only allowed from a local network")
	ErrInvalidSetupToken       = errors.New("auth: setup link is invalid or expired")
)

// LockedError: password logins for the account are temporarily refused.
type LockedError struct{ Until time.Time }

func (e *LockedError) Error() string { return "auth: account temporarily locked" }

// BannedError: the client address is temporarily banned.
type BannedError struct{ Until time.Time }

func (e *BannedError) Error() string { return "auth: address temporarily banned" }

// WeakPasswordError carries the policy message for the UI.
type WeakPasswordError struct{ Msg string }

func (e *WeakPasswordError) Error() string { return e.Msg }

// Client describes the caller of an auth operation.
type Client struct {
	IP        string
	Origin    netx.Origin
	UserAgent string
	ReqID     string
	// RPID and RPOrigin are the WebAuthn relying-party id and origin derived from the request host.
	RPID, RPOrigin string
	// DeviceToken is the trusted-device cookie value, if the browser sent one.
	DeviceToken string
}

// FactorStatus tells whether a user has a second factor enrolled (TOTP, recovery codes and passkeys).
type FactorStatus interface {
	Has2FA(ctx context.Context, username string) (bool, error)
}

// Config of the service.
type Config struct {
	Require2FA                   string // none | admins | all
	TrustedDeviceDays            int    // 0 disables "remember this device"
	AdminRemoteTrustedDeviceDays int    // cap for administrators signing in from a remote origin
	AllowPasskeySole             bool   // a passkey alone satisfies both factors
	Issuer                       string // label shown by authenticator apps
}

// Service orchestrates login, sessions, throttling, audit and the helper.
type Service struct {
	cfg      Config
	priv     priv.Caller
	ident    identity.Resolver
	Sessions *Sessions
	throttle *Throttle
	audit    *audit.Log
	clk      clock.Clock
	log      *slog.Logger
	factors  FactorStatus
	accounts identity.AccountStore // accounts whose credentials live in Yubeos (nil: none configured)
	breach   PasswordBreachChecker // HIBP lookup when auth.breachCheck is on (nil: off)

	chMu       sync.Mutex
	challenges map[string]*pending

	epochMu    sync.Mutex
	epochCheck map[string]time.Time // sid → last epoch verification
}

type Deps struct {
	Config   Config
	Priv     priv.Caller
	Identity identity.Resolver
	Sessions *Sessions
	Throttle *Throttle
	Audit    *audit.Log
	Clock    clock.Clock
	Log      *slog.Logger
	Factors  FactorStatus
	Accounts identity.AccountStore
	Breach   PasswordBreachChecker
}

func NewService(d Deps) *Service {
	s := &Service{cfg: d.Config, priv: d.Priv, ident: d.Identity, Sessions: d.Sessions, throttle: d.Throttle, audit: d.Audit,
		clk: d.Clock, log: d.Log, factors: d.Factors, accounts: d.Accounts, breach: d.Breach, epochCheck: map[string]time.Time{}, challenges: map[string]*pending{}}
	if s.clk == nil {
		s.clk = clock.Real{}
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.factors == nil {
		s.factors = liveFactors{s} // passkeys (daemon DB) + TOTP/recovery (helper store)
	}
	return s
}

// InGlobalCoolDown reports the instance-wide login cool-down (docs/AUTHENTICATION §8). A database error is
// logged and treated as "no cool-down": availability over an extra 2 s of latency.
func (s *Service) InGlobalCoolDown(ctx context.Context) bool {
	if s.throttle == nil {
		return false
	}
	on, err := s.throttle.GlobalCoolDown(ctx)
	if err != nil {
		s.log.Warn("could not read the global failure counter", "err", err)
		return false
	}
	return on
}

func (s *Service) meta(c Client, actor string, role identity.Role) priv.Meta {
	return priv.Meta{ReqID: c.ReqID, Actor: actor, Role: string(role), IP: c.IP}
}

func (s *Service) auditEv(ctx context.Context, c Client, actor string, role identity.Role, action, target, result string, params map[string]any) {
	_ = s.audit.Append(ctx, audit.Entry{Actor: actor, Role: string(role), IP: c.IP, ReqID: c.ReqID, Action: action, Target: target, Result: result, Params: params})
}

// failLog writes the line the packaged fail2ban filter matches (docs/AUTHENTICATION.md §8).
func (s *Service) failLog(user, ip, reason string) {
	s.log.Warn(fmt.Sprintf("yubeos-auth fail user=%s ip=%s reason=%s", sanitizeLog(user), ip, reason))
}

func sanitizeLog(s string) string {
	s = normUser(s)
	var b strings.Builder
	for _, r := range s {
		if r > 32 && r < 127 && r != '=' {
			b.WriteRune(r)
		} else {
			b.WriteRune('?')
		}
	}
	return b.String()
}

func mapPrivErr(err error) error {
	if err == nil {
		return nil
	}
	var pe *priv.Error
	if errors.As(err, &pe) {
		switch pe.Code {
		case priv.CodeUnavailable, priv.CodeTimeout:
			return ErrPrivUnavailable
		case priv.CodeWeakPassword:
			return &WeakPasswordError{Msg: pe.Message}
		case priv.CodeInvalidToken:
			return ErrInvalidSetupToken
		case priv.CodeForbidden:
			return ErrInvalidCredentials
		}
	}
	return err
}

// LoginResult is returned by a successful Login.
type LoginResult struct {
	Token   string // cookie value; empty when Challenge is set
	Session Session
	Role    identity.Role
	// Challenge is set when the password was right but a second factor is still needed (HTTP 202).
	Challenge *Challenge
	// DeviceToken is a new or rotated trusted-device cookie value to send to the browser ("" = leave as is).
	DeviceToken string
}

// Login verifies the password through the helper and applies lockout, ban and second-factor policy.
func (s *Service) Login(ctx context.Context, username, password string, c Client) (*LoginResult, error) {
	user := normUser(username)

	if c.Origin == netx.Remote {
		if until, banned, err := s.throttle.IPBanned(ctx, c.IP); err == nil && banned {
			s.auditEv(ctx, c, user, "", "auth.login.denied", "", audit.Denied, map[string]any{"reason": "ip-banned"})
			return nil, &BannedError{Until: until}
		}
	}
	if until, locked, err := s.throttle.AccountLocked(ctx, user); err == nil && locked {
		s.auditEv(ctx, c, user, "", "auth.login.denied", "", audit.Denied, map[string]any{"reason": "locked-out"})
		return nil, &LockedError{Until: until}
	}

	var v struct {
		OK    bool  `json:"ok"`
		Epoch int64 `json:"epoch"`
	}
	info, exists := s.ident.Lookup(ctx, user)
	// Accounts whose credentials live in Yubeos are verified here; every other account is checked by the helper against
	// the OS password, exactly as before (docs/AUTHENTICATION.md §9).
	if exists && info.Source == identity.SourceYubeos {
		v.OK = s.checkYubeosPassword(ctx, user, password)
	} else if err := s.priv.Call(ctx, "auth.password.verify", s.meta(c, user, ""), map[string]string{"username": user, "password": password}, &v); err != nil {
		return nil, mapPrivErr(err)
	}
	reason := ""
	switch {
	case !v.OK:
		reason = "bad-credentials"
	case !exists:
		reason = "no-account"
	case !info.Enabled:
		reason = "disabled"
	case info.Role == "":
		reason = "no-role"
	}
	if reason != "" {
		lockedNow, bannedNow, _ := s.throttle.Failure(ctx, user, c.IP, c.Origin, reason)
		s.failLog(user, c.IP, reason)
		s.auditEv(ctx, c, user, "", "auth.login.fail", "", audit.Fail, map[string]any{"reason": reason})
		if lockedNow {
			s.auditEv(ctx, c, user, "", "auth.lockout", "", audit.Denied, nil)
		}
		if bannedNow {
			s.auditEv(ctx, c, "", "", "auth.ipban", c.IP, audit.Denied, nil)
		}
		return nil, ErrInvalidCredentials // identical for every reason: no enumeration
	}

	// Password is correct from here on.
	_ = s.throttle.Success(ctx, user, c.IP)
	need := NeedsSecondFactor(s.cfg.Require2FA, info.Role, c.Origin)
	has, err := s.factors.Has2FA(ctx, user)
	if err != nil {
		return nil, err
	}
	enrollOnly := false
	switch {
	case need && has:
		// A trusted device (docs/AUTHENTICATION.md §5) skips only the second-factor prompt, never the password.
		if id, newTok, ok := s.checkDevice(ctx, user, c.DeviceToken, c); ok {
			res, err := s.finishLogin(ctx, user, info, v.Epoch, []string{"password", "device"}, false, id, c)
			if err == nil {
				res.DeviceToken = newTok
			}
			return res, err
		}
		ch, err := s.beginLogin(ctx, user, info, v.Epoch, c)
		if err != nil {
			return nil, err
		}
		s.auditEv(ctx, c, user, info.Role, "auth.login.2fa-required", "", audit.OK, nil)
		return &LoginResult{Challenge: ch, Role: info.Role}, nil
	case need && !has && c.Origin == netx.Remote:
		s.auditEv(ctx, c, user, info.Role, "auth.login.denied", "", audit.Denied, map[string]any{"reason": "enrollment-required-local"})
		return nil, ErrEnrollmentRequiredLocal
	case need && !has:
		enrollOnly = true // local origin: restricted session that can only enrol a second factor
	}

	tok, sess, err := s.Sessions.Create(ctx, CreateParams{Username: user, UID: info.UID, Role: info.Role, IP: c.IP, UserAgent: c.UserAgent,
		Origin: c.Origin, Factors: []string{"password"}, EnrollmentRequired: enrollOnly, CredEpoch: v.Epoch})
	if err != nil {
		return nil, err
	}
	s.auditEv(ctx, c, user, info.Role, "auth.login.ok", "", audit.OK, map[string]any{"origin": string(c.Origin), "enrollmentRequired": enrollOnly})
	return &LoginResult{Token: tok, Session: sess, Role: info.Role}, nil
}

// Authenticated is the result of validating a session cookie.
type Authenticated struct {
	Session   Session
	Role      identity.Role
	Source    identity.Source // where the credentials live
	LinuxUser string          // the Linux account behind it, when there is one
	NewToken  string          // non-empty: the cookie value rotated; send it to the browser
}

const (
	identityRecheck = 60 * time.Second
)

// Authenticate validates a cookie, re-checks the Linux account/role and the credential epoch (≤ every 60 s).
func (s *Service) Authenticate(ctx context.Context, token string) (*Authenticated, error) {
	sess, newTok, err := s.Sessions.Lookup(ctx, token)
	if err != nil {
		return nil, err
	}
	info, ok := s.ident.Lookup(ctx, sess.Username)
	if !ok || !info.Enabled || info.Role == "" {
		_, _ = s.Sessions.RevokeSID(ctx, sess.Username, sess.SID)
		return nil, ErrNoSession
	}
	now := s.clk.Now()
	s.epochMu.Lock()
	last, seen := s.epochCheck[sess.SID]
	due := !seen || now.Sub(last) >= identityRecheck
	if due {
		s.epochCheck[sess.SID] = now
	}
	s.epochMu.Unlock()
	// The credential epoch lives in the helper's store: a Yubeos account has no record there and nothing to compare.
	if due && info.Source != identity.SourceYubeos {
		var e struct {
			Epoch int64 `json:"epoch"`
		}
		if err := s.priv.Call(ctx, "auth.epoch.get", priv.Meta{Actor: sess.Username}, map[string]string{"username": sess.Username}, &e); err == nil {
			if e.Epoch != sess.CredEpoch {
				_, _ = s.Sessions.RevokeSID(ctx, sess.Username, sess.SID)
				return nil, ErrNoSession
			}
		} else if sess.Origin == netx.Remote {
			// TD-023: from a non-local origin the epoch check fails closed. An unreachable helper must not keep a
			// potentially stale remote session alive, because a reset made on the host (or by the helper) could have
			// happened while it was down. Local origins keep the old fail-open behaviour so a helper restart does not
			// sign out someone standing in front of the machine.
			s.log.Warn("credential epoch check failed on a remote session: signing it out", "err", err, "user", sess.Username)
			_, _ = s.Sessions.RevokeSID(ctx, sess.Username, sess.SID)
			return nil, ErrNoSession
		} else {
			s.log.Warn("credential epoch check skipped: helper unavailable (local session)", "err", err)
		}
	}
	return &Authenticated{Session: *sess, Role: info.Role, Source: info.Source, LinuxUser: info.LinuxUser, NewToken: newTok}, nil
}

// Logout revokes the session behind token.
func (s *Service) Logout(ctx context.Context, a *Authenticated, token string, c Client) {
	_ = s.Sessions.Revoke(ctx, token)
	s.auditEv(ctx, c, a.Session.Username, a.Role, "auth.logout", "", audit.OK, nil)
}

// RecentAuthFailures is the per-address failure count the health rules read (docs/modules/health.md). It never
// returns a username: brute-force triage needs the address, not the guessed accounts.
func (s *Service) RecentAuthFailures(ctx context.Context, window time.Duration) ([]AuthFailures, error) {
	if s.throttle == nil {
		return nil, nil
	}
	return s.throttle.RecentFailures(ctx, window)
}

// NewDevice is one account's count of trusted devices created inside the window.
type NewDevice struct {
	User  string
	Count int
}

// RecentNewDevices groups trusted devices created in the window by account, busiest first.
func (s *Service) RecentNewDevices(ctx context.Context, window time.Duration) ([]NewDevice, error) {
	if s == nil || s.Sessions == nil || s.Sessions.db == nil {
		return nil, nil
	}
	if window <= 0 {
		window = 24 * time.Hour
	}
	cutoff := s.clk.Now().Add(-window).UnixMilli()
	rows, err := s.Sessions.db.QueryContext(ctx, `SELECT username, COUNT(*) FROM trusted_devices WHERE created_at >= ? GROUP BY username ORDER BY 2 DESC, 1`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NewDevice
	for rows.Next() {
		var d NewDevice
		if err := rows.Scan(&d.User, &d.Count); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Lockout is one account's count of lockouts inside the window.
type Lockout struct {
	User  string
	Count int
}

// RecentLockouts groups account lockouts (audit action auth.lockout) in the window by account.
func (s *Service) RecentLockouts(ctx context.Context, window time.Duration) ([]Lockout, error) {
	if s == nil || s.audit == nil {
		return nil, nil
	}
	if window <= 0 {
		window = time.Hour
	}
	actors, err := s.audit.RecentActors(ctx, "auth.lockout", window)
	if err != nil {
		return nil, err
	}
	out := make([]Lockout, 0, len(actors))
	for _, a := range actors {
		out = append(out, Lockout{User: a.Actor, Count: a.Count})
	}
	return out, nil
}

// Setup consumes a one-time setup link (local origin only) and sets the first password.
func (s *Service) Setup(ctx context.Context, token, newPassword string, c Client) error {
	if c.Origin != netx.Local {
		s.auditEv(ctx, c, "", "", "auth.setup-link.consume", "", audit.Denied, map[string]any{"reason": "remote-origin"})
		return ErrNotLocal
	}
	if _, banned, _ := s.throttle.IPBanned(ctx, c.IP); banned {
		return &BannedError{}
	}
	if err := s.checkBreached(ctx, newPassword); err != nil {
		s.auditEv(ctx, c, "", "", "auth.setup-link.consume", "", audit.Fail, map[string]any{"reason": "breached-password"})
		return err
	}
	var out struct {
		Username string `json:"username"`
	}
	err := s.priv.Call(ctx, "auth.setup.consume", s.meta(c, "", ""), map[string]string{"token": token, "newPassword": newPassword}, &out)
	if err != nil {
		err = mapPrivErr(err)
		if errors.Is(err, ErrInvalidSetupToken) {
			s.failLog("", c.IP, "bad-setup-token")
			s.auditEv(ctx, c, "", "", "auth.setup-link.consume", "", audit.Fail, nil)
		}
		return err
	}
	_, _ = s.Sessions.RevokeUser(ctx, out.Username, "")
	s.auditEv(ctx, c, out.Username, "", "auth.setup-link.consume", out.Username, audit.OK, nil)
	return nil
}

// ChangePassword verifies the current password in the helper, sets the new one and revokes the user's other sessions.
// (Second-factor step-up is separate: see Service.StepUp in factors.go.)
func (s *Service) ChangePassword(ctx context.Context, a *Authenticated, current, next string, c Client) error {
	user := a.Session.Username
	if until, locked, _ := s.throttle.AccountLocked(ctx, user); locked {
		return &LockedError{Until: until}
	}
	if err := s.checkBreached(ctx, next); err != nil {
		s.auditEv(ctx, c, user, a.Role, "auth.password.change", "", audit.Fail, map[string]any{"reason": "breached-password"})
		return err
	}
	if a.Source == identity.SourceYubeos {
		return s.changeYubeosPassword(ctx, a, current, next, c)
	}
	err := s.priv.Call(ctx, "auth.password.change", s.meta(c, user, a.Role),
		map[string]string{"username": user, "currentPassword": current, "newPassword": next}, nil)
	if err != nil {
		err = mapPrivErr(err)
		if errors.Is(err, ErrInvalidCredentials) {
			_, _, _ = s.throttle.Failure(ctx, user, c.IP, c.Origin, "bad-current-password")
			s.failLog(user, c.IP, "bad-current-password")
			s.auditEv(ctx, c, user, a.Role, "auth.password.change", "", audit.Fail, nil)
		}
		return err
	}
	_ = s.throttle.Success(ctx, user, c.IP)
	_, _ = s.Sessions.RevokeUser(ctx, user, a.Session.SID)
	// The helper bumped the credential epoch; our own session survives, so adopt the new epoch.
	var e struct {
		Epoch int64 `json:"epoch"`
	}
	if err := s.priv.Call(ctx, "auth.epoch.get", priv.Meta{Actor: user}, map[string]string{"username": user}, &e); err == nil {
		_ = s.Sessions.SetEpoch(ctx, a.Session.SID, e.Epoch)
	}
	s.epochMu.Lock()
	delete(s.epochCheck, a.Session.SID)
	s.epochMu.Unlock()
	s.auditEv(ctx, c, user, a.Role, "auth.password.change", "", audit.OK, nil)
	_ = s.RevokeAllDevices(ctx, user, "password-changed") // trusted devices vouch for the old credential
	return nil
}

// Purge removes expired sessions and old throttling records; also forgets epoch-check bookkeeping of dead sessions.
func (s *Service) Purge(ctx context.Context) error {
	if err := s.Sessions.Purge(ctx); err != nil {
		return err
	}
	if err := s.throttle.Purge(ctx); err != nil {
		return err
	}
	s.epochMu.Lock()
	cut := s.clk.Now().Add(-time.Hour)
	for sid, at := range s.epochCheck {
		if at.Before(cut) {
			delete(s.epochCheck, sid)
		}
	}
	s.epochMu.Unlock()
	return nil
}
