package api

import (
	"net/http"
	"time"

	"github.com/serpis172/Yubeos/internal/auth"
	"github.com/serpis172/Yubeos/internal/problem"
)

// API tokens (TD-021), implementing the contract that has existed since Phase 1b: a user manages its own tokens,
// creation needs a step-up, and a token never has more rights than its creator had.

type apiTokenDTO struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

func (s *Server) registerTokenRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/auth/tokens", s.require(RoleUser, s.listTokens))
	mux.Handle("POST /api/v1/auth/tokens", s.require(RoleUser, s.createToken, stepUp()))
	mux.Handle("DELETE /api/v1/auth/tokens/{id}", s.require(RoleUser, s.revokeToken))
}

// hasScope reports whether scopes contains want.
func hasScope(scopes []string, want string) bool {
	for _, s := range scopes {
		if s == want {
			return true
		}
	}
	return false
}

// tokenAllows decides whether a bearer token may use a route. Reading needs no particular scope (every token can read
// what its creator could read); a mutating request needs admin, or the route's own scope — so a `read` token can no
// longer upload or delete, and a `files` token can write only under /files/* (docs/SECURITY.md §5).
func tokenAllows(scopes []string, method, routeScope string) bool {
	if !isUnsafe(method) {
		return true
	}
	if hasScope(scopes, "admin") {
		return true
	}
	return routeScope != "" && hasScope(scopes, routeScope)
}

func apiTokenDTOOf(t auth.Token) apiTokenDTO {
	scopes := t.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	return apiTokenDTO{ID: t.ID, Name: t.Name, Scopes: scopes, ExpiresAt: t.ExpiresAt, LastUsedAt: t.LastUsedAt}
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if s.opts.Tokens == nil {
		writeJSON(w, http.StatusOK, []apiTokenDTO{})
		return
	}
	list, err := s.opts.Tokens.List(r.Context(), p.Username)
	if err != nil {
		s.opts.Log.Error("tokens list", "err", err)
		problem.Internal(w, r)
		return
	}
	out := make([]apiTokenDTO, 0, len(list))
	for _, t := range list {
		out = append(out, apiTokenDTOOf(t))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if s.opts.Tokens == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "tokens-unavailable", "API tokens are not available",
			"this instance has no credential database (demo mode)")
		return
	}
	var req struct {
		Name          string   `json:"name"`
		Scopes        []string `json:"scopes"`
		ExpiresInDays int      `json:"expiresInDays"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.ExpiresInDays == 0 {
		req.ExpiresInDays = 90
	}
	if req.Name == "" || len(req.Name) > 60 || req.ExpiresInDays < 1 || req.ExpiresInDays > 365 {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid token request",
			"name is required (1..60 characters) and expiresInDays must be 1..365")
		return
	}
	scopes, err := auth.NormalizeScopes(req.Scopes)
	if err != nil {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid scopes", err.Error())
		return
	}
	for _, sc := range scopes {
		if sc == "admin" && p.Role != RoleAdmin {
			problem.Forbidden(w, r, "only an administrator can issue an administrator token")
			return
		}
	}
	secret, tok, err := s.opts.Tokens.Create(r.Context(), p.Username, scopes, req.Name, time.Duration(req.ExpiresInDays)*24*time.Hour)
	if err != nil {
		s.opts.Log.Error("token create", "err", err)
		problem.Write(w, r, http.StatusInternalServerError, "internal", "Could not create the token", "")
		return
	}
	s.opts.Log.Info("api token created", "user", p.Username, "id", tok.ID, "scopes", scopes, "reqId", RequestID(r.Context()))
	dto := apiTokenDTOOf(tok)
	writeJSON(w, http.StatusCreated, map[string]any{"token": secret, "id": dto.ID, "name": dto.Name,
		"scopes": dto.Scopes, "expiresAt": dto.ExpiresAt, "lastUsedAt": dto.LastUsedAt})
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if s.opts.Tokens == nil {
		problem.NotFound(w, r)
		return
	}
	ok, err := s.opts.Tokens.Revoke(r.Context(), p.Username, r.PathValue("id"))
	if err != nil {
		problem.Internal(w, r)
		return
	}
	if !ok {
		problem.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
