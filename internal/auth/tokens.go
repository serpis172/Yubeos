package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/clock"
	"github.com/serpis172/Yubeos/internal/identity"
)

// API tokens (TD-021): long-lived bearer credentials for scripts and integrations. The secret is shown exactly
// once, only its SHA-256 is stored, and a token never outlives its expiry. Tokens are not sessions: they cannot
// be used for step-up, they carry no CSRF token (there is no ambient cookie) and they act with their own role.

// ErrInvalidToken is returned for unknown, expired or malformed tokens.
var ErrInvalidToken = errors.New("auth: invalid or expired token")

// Token is the metadata of an API token (never the secret).
type Token struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Role       string     `json:"role"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

// validScopes are the scopes in the OpenAPI contract. "admin" also implies the admin role; tokens never have more
// rights than their creator had when they were issued.
var validScopes = map[string]bool{"read": true, "files": true, "admin": true}

// NormalizeScopes validates and de-duplicates the requested scopes.
func NormalizeScopes(in []string) ([]string, error) {
	if len(in) == 0 {
		return []string{"read"}, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if !validScopes[s] {
			return nil, fmt.Errorf("auth: unknown token scope %q", s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

func roleForScopes(scopes []string) identity.Role {
	for _, s := range scopes {
		if s == "admin" {
			return identity.Admin
		}
	}
	return identity.User
}

// PrincipalToken is the result of authenticating a bearer secret.
type PrincipalToken struct {
	Username string
	Token    Token
}

// Tokens is the token store: create, list, revoke and authenticate.
type Tokens struct {
	DB  *sql.DB
	Clk clock.Clock
}

func (t *Tokens) clock() clock.Clock {
	if t.Clk == nil {
		return clock.Real{}
	}
	return t.Clk
}

const tokenPrefix = "ybt_"

// Create issues a new token for username with the given role (the caller decides it, never above its own role)
// and lifetime. The returned secret is the only time it exists in clear text.
func (t *Tokens) Create(ctx context.Context, username string, scopes []string, name string, ttl time.Duration) (string, Token, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 60 {
		return "", Token{}, errors.New("auth: token name must be 1..60 characters")
	}
	if ttl < time.Hour || ttl > 365*24*time.Hour {
		return "", Token{}, errors.New("auth: token lifetime must be between 1 hour and 365 days")
	}
	var err error
	if scopes, err = NormalizeScopes(scopes); err != nil {
		return "", Token{}, err
	}
	role := roleForScopes(scopes)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", Token{}, err
	}
	secret := tokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(secret))
	now := t.clock().Now()
	idBytes := make([]byte, 9)
	if _, err := rand.Read(idBytes); err != nil {
		return "", Token{}, err
	}
	id := "tok_" + base64.RawURLEncoding.EncodeToString(idBytes)
	scopesJSON, _ := json.Marshal(map[string]any{"role": string(role), "scopes": scopes})
	tok := Token{ID: id, Name: name, Role: string(role), Scopes: scopes, CreatedAt: now, ExpiresAt: now.Add(ttl)}
	_, err = t.DB.ExecContext(ctx, `INSERT INTO api_tokens(id, username, name, token_hash, scopes, created_at, expires_at)
		VALUES(?,?,?,?,?,?,?)`, id, username, name, sum[:], string(scopesJSON), now.UnixMilli(), tok.ExpiresAt.UnixMilli())
	if err != nil {
		return "", Token{}, err
	}
	return secret, tok, nil
}

// List returns the caller's tokens, newest first.
func (t *Tokens) List(ctx context.Context, username string) ([]Token, error) {
	rows, err := t.DB.QueryContext(ctx, `SELECT id, name, scopes, created_at, expires_at, last_used_at FROM api_tokens
		WHERE username=? ORDER BY created_at DESC`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Token{}
	for rows.Next() {
		var (
			tok    Token
			scopes string
			ca, ea int64
			lu     sql.NullInt64
		)
		if err := rows.Scan(&tok.ID, &tok.Name, &scopes, &ca, &ea, &lu); err != nil {
			return nil, err
		}
		tok.Role, tok.Scopes = scopesOf(scopes)
		tok.CreatedAt = time.UnixMilli(ca)
		tok.ExpiresAt = time.UnixMilli(ea)
		if lu.Valid {
			v := time.UnixMilli(lu.Int64)
			tok.LastUsedAt = &v
		}
		out = append(out, tok)
	}
	return out, rows.Err()
}

// Revoke deletes one of the caller's own tokens. It reports whether a row was deleted.
func (t *Tokens) Revoke(ctx context.Context, username, id string) (bool, error) {
	res, err := t.DB.ExecContext(ctx, `DELETE FROM api_tokens WHERE id=? AND username=?`, id, username)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Authenticate resolves a bearer secret. It fails closed on unknown or expired tokens and records last use at most
// once a minute (so a busy script does not hammer the database).
func (t *Tokens) Authenticate(ctx context.Context, secret string) (PrincipalToken, error) {
	if !strings.HasPrefix(secret, tokenPrefix) || len(secret) < 20 || len(secret) > 200 {
		return PrincipalToken{}, ErrInvalidToken
	}
	sum := sha256.Sum256([]byte(secret))
	var (
		tok    Token
		scopes string
		ca, ea int64
		lu     sql.NullInt64
		user   string
	)
	err := t.DB.QueryRowContext(ctx, `SELECT id, username, name, scopes, created_at, expires_at, last_used_at
		FROM api_tokens WHERE token_hash=?`, sum[:]).Scan(&tok.ID, &user, &tok.Name, &scopes, &ca, &ea, &lu)
	if errors.Is(err, sql.ErrNoRows) {
		return PrincipalToken{}, ErrInvalidToken
	}
	if err != nil {
		return PrincipalToken{}, err
	}
	now := t.clock().Now()
	if ea <= now.UnixMilli() {
		return PrincipalToken{}, ErrInvalidToken
	}
	tok.Role, tok.Scopes = scopesOf(scopes)
	tok.CreatedAt = time.UnixMilli(ca)
	tok.ExpiresAt = time.UnixMilli(ea)
	if lu.Valid {
		v := time.UnixMilli(lu.Int64)
		tok.LastUsedAt = &v
	}
	if !lu.Valid || now.Sub(time.UnixMilli(lu.Int64)) > time.Minute {
		_, _ = t.DB.ExecContext(ctx, `UPDATE api_tokens SET last_used_at=? WHERE id=?`, now.UnixMilli(), tok.ID)
	}
	return PrincipalToken{Username: user, Token: tok}, nil
}

func scopesOf(raw string) (role string, scopes []string) {
	var m struct {
		Role   string   `json:"role"`
		Scopes []string `json:"scopes"`
	}
	if json.Unmarshal([]byte(raw), &m) != nil {
		return string(identity.User), []string{"read"}
	}
	if normalized, err := NormalizeScopes(m.Scopes); err == nil {
		scopes = normalized
	}
	if len(scopes) == 0 {
		scopes = []string{"read"}
	}
	role = m.Role
	if role != string(identity.Admin) && role != string(identity.User) {
		role = string(roleForScopes(scopes))
	}
	return role, scopes
}

// String keeps secrets out of logs if a token value is ever printed.
func (t Token) String() string { return fmt.Sprintf("Token(%s, %s)", t.ID, t.Name) }
