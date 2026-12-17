package auth

import (
	"context"
	"crypto/sha1" // #nosec G505 -- HIBP k-anonymity API requires the SHA-1 prefix, never a password hash at rest
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrBreachedPassword is returned when the breach check enabled by auth.breachCheck finds the new password in a
// public breach corpus (docs/AUTHENTICATION.md §9).
var ErrBreachedPassword = errors.New("auth: this password appears in a known data breach")

// PasswordBreachChecker answers whether a password is known to be breached. The HIBP client below implements it
// with k-anonymity: only the first five hex digits of the SHA-1 hash leave the daemon.
type PasswordBreachChecker interface {
	Breached(ctx context.Context, password string) (bool, error)
}

// HIBP is the Have I Been Pwned range API client (https://haveibeenpwned.com/API/v3#PwnedPasswords).
type HIBP struct {
	Client *http.Client
	// BaseURL defaults to https://api.pwnedpasswords.com; tests point it at an httptest server.
	BaseURL string
}

const hibpMaxBody = 1 << 20

func (h *HIBP) Breached(ctx context.Context, password string) (bool, error) {
	if password == "" {
		return false, nil
	}
	base := strings.TrimRight(h.BaseURL, "/")
	if base == "" {
		base = "https://api.pwnedpasswords.com"
	}
	sum := sha1.Sum([]byte(password))
	hexSum := strings.ToUpper(hex.EncodeToString(sum[:]))
	prefix, suffix := hexSum[:5], hexSum[5:]
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/range/"+prefix, nil)
	if err != nil {
		return false, err
	}
	// Padding makes the response size independent of the prefix, so the network does not leak how many matches exist.
	req.Header.Set("Add-Padding", "true")
	req.Header.Set("User-Agent", "Yubeos")
	client := h.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("auth: HIBP answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, hibpMaxBody))
	if err != nil {
		return false, err
	}
	want := []byte(suffix)
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		got, count, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		// Constant-time compare: the suffix is public data from the response, but this keeps the loop uniform.
		if subtle.ConstantTimeCompare([]byte(strings.ToUpper(strings.TrimSpace(got))), want) == 1 &&
			strings.TrimSpace(count) != "" && strings.TrimSpace(count) != "0" {
			return true, nil
		}
	}
	return false, nil
}

// checkBreached runs the configured breach check. A network failure is logged and the password is allowed: an
// offline NAS must not lock every user out because the lookup service is unreachable. A positive answer refuses the
// password with ErrBreachedPassword.
func (s *Service) checkBreached(ctx context.Context, password string) error {
	if s.breach == nil {
		return nil
	}
	bad, err := s.breach.Breached(ctx, password)
	if err != nil {
		s.log.Warn("breached-password check failed; the password was allowed", "err", err)
		return nil
	}
	if bad {
		return ErrBreachedPassword
	}
	return nil
}

// CheckNewPassword applies the configured breach check to a password set by an administrator (account creation or
// reset) before it is hashed. It is a no-op when auth.breachCheck is off.
func (s *Service) CheckNewPassword(ctx context.Context, password string) error {
	if s == nil {
		return nil
	}
	return s.checkBreached(ctx, password)
}
