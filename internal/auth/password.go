package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Password policy for accounts whose credentials live in Yubeos (docs/AUTHENTICATION.md §9). Linux-backed accounts keep
// the policy of the machine.
const (
	MinPassword = 12
	MaxPassword = 256
)

// ErrWeakPassword is returned by HashPassword when the password does not meet the policy.
var ErrWeakPassword = errors.New("auth: password does not meet the policy")

// Argon2id parameters: OWASP's second recommended configuration (64 MiB, t=3, p=2).
const (
	argonMemory  = 64 * 1024
	argonTime    = 3
	argonThreads = 2
	argonKeyLen  = 32
	argonSaltLen = 16
)

// HashPassword returns a PHC string ($argon2id$v=19$m=...,t=...,p=...$salt$hash) for pw.
func HashPassword(pw string) (string, error) {
	if err := CheckPasswordPolicy(pw); err != nil {
		return "", err
	}
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("auth: salt: %w", err)
	}
	sum := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(sum)), nil
}

// CheckPasswordPolicy returns ErrWeakPassword (with a readable message) when pw is unusable.
func CheckPasswordPolicy(pw string) error {
	switch {
	case len(pw) < MinPassword:
		return fmt.Errorf("%w: at least %d characters", ErrWeakPassword, MinPassword)
	case len(pw) > MaxPassword:
		return fmt.Errorf("%w: at most %d characters", ErrWeakPassword, MaxPassword)
	case strings.TrimSpace(pw) == "":
		return fmt.Errorf("%w: the password is only whitespace", ErrWeakPassword)
	}
	return nil
}

// CheckPassword verifies pw against a PHC string. A malformed or empty hash is never a match.
func CheckPassword(encoded, pw string) bool {
	params, salt, want, err := parsePHC(encoded)
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, params.time, params.memory, params.threads, uint32(len(want))) // #nosec G115 -- len fits
	return subtle.ConstantTimeCompare(got, want) == 1
}

type argonParams struct {
	memory  uint32
	time    uint32
	threads uint8
}

func parsePHC(encoded string) (argonParams, []byte, []byte, error) {
	parts := strings.Split(strings.TrimSpace(encoded), "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return argonParams{}, nil, nil, errors.New("auth: not an argon2id hash")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return argonParams{}, nil, nil, errors.New("auth: unsupported argon2 version")
	}
	var p argonParams
	var mem, iters uint32
	var lanes uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &iters, &lanes); err != nil {
		return argonParams{}, nil, nil, errors.New("auth: invalid argon2 parameters")
	}
	// Refuse absurd parameters: a hostile row must not turn a login into a memory bomb.
	if mem < 8*1024 || mem > 1024*1024 || iters < 1 || iters > 10 || lanes < 1 || lanes > 8 {
		return argonParams{}, nil, nil, errors.New("auth: argon2 parameters out of range")
	}
	p = argonParams{memory: mem, time: iters, threads: lanes}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 {
		return argonParams{}, nil, nil, errors.New("auth: invalid salt")
	}
	sum, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(sum) < 16 {
		return argonParams{}, nil, nil, errors.New("auth: invalid hash")
	}
	return p, salt, sum, nil
}
