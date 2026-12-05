package api

import (
	"errors"
	"net/http"
	"os/user"
	"strings"

	"github.com/serpis172/Yubeos/internal/auth"
	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/problem"
)

// Yubeos accounts (docs/AUTHENTICATION.md §9, docs/modules/access.md §6): an administrator creates, promotes, disables,
// re-enables, resets the password of and deletes accounts without touching the machine. An account whose credentials
// live here is `yubeos`; one created with `yubeosctl user add` keeps its OS password and is `linux`. Both types may map
// a Linux account (`linuxUser`) for the terminal and SMB.
func (s *Server) registerUserRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/users", s.require(RoleAdmin, s.usersList))
	mux.Handle("POST /api/v1/users", s.require(RoleAdmin, s.usersCreate, stepUp()))
	mux.Handle("PATCH /api/v1/users/{username}", s.require(RoleAdmin, s.usersUpdate, stepUp()))
	mux.Handle("PUT /api/v1/users/{username}/password", s.require(RoleAdmin, s.usersPassword, stepUp()))
	mux.Handle("DELETE /api/v1/users/{username}", s.require(RoleAdmin, s.usersDelete, stepUp()))
}

// accountView is an account plus the Yubeos groups it is in.
type accountView struct {
	identity.Account
	Groups []string `json:"groups"`
}

func (s *Server) accountStore(w http.ResponseWriter, r *http.Request) (identity.AccountStore, bool) {
	if s.opts.Accounts == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "accounts-unavailable", "Account management is not available",
			"the daemon has no account store")
		return nil, false
	}
	return s.opts.Accounts, true
}

func (s *Server) writeAccountError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, identity.ErrInvalid):
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid account", err.Error())
	case errors.Is(err, identity.ErrAccountExists):
		problem.Write(w, r, http.StatusConflict, "conflict", "The account already exists", err.Error())
	case errors.Is(err, identity.ErrAccountAbsent):
		problem.NotFound(w, r)
	case errors.Is(err, auth.ErrWeakPassword):
		problem.Write(w, r, http.StatusUnprocessableEntity, "weak-password", "The password does not meet the policy",
			"at least 12 characters, at most 256")
	default:
		s.opts.Log.Error("account operation failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
	}
}

func (s *Server) usersList(w http.ResponseWriter, r *http.Request) {
	st, ok := s.accountStore(w, r)
	if !ok {
		return
	}
	accts, err := st.Accounts(r.Context())
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	groups := map[string][]string{}
	if s.opts.Access != nil && s.opts.Access.Store != nil {
		if us, err := s.opts.Access.Store.Users(r.Context()); err == nil {
			for _, u := range us {
				groups[u.Username] = u.Groups
			}
		}
	}
	out := make([]accountView, 0, len(accts))
	for _, a := range accts {
		g := groups[a.Username]
		if g == nil {
			g = []string{}
		}
		out = append(out, accountView{Account: a, Groups: g})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) usersCreate(w http.ResponseWriter, r *http.Request) {
	st, ok := s.accountStore(w, r)
	if !ok {
		return
	}
	var req struct {
		Username  string `json:"username"`
		Role      string `json:"role"`
		Password  string `json:"password"`
		LinuxUser string `json:"linuxUser"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if !identity.ValidUsername(req.Username) {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid account name",
			"1..32 characters: lowercase letters, digits, '.', '-' or '_', starting with a letter or '_'")
		return
	}
	role := identity.Role(strings.TrimSpace(req.Role))
	if role == "" {
		role = identity.User
	}
	if role != identity.Admin && role != identity.User {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid role", "the role must be admin or user")
		return
	}
	if linuxUser := strings.TrimSpace(req.LinuxUser); linuxUser != "" {
		if !identity.ValidUsername(linuxUser) {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid Linux account", "the Linux account name is not valid")
			return
		}
		if _, err := user.Lookup(linuxUser); err != nil {
			problem.Write(w, r, http.StatusUnprocessableEntity, "no-linux-account",
				"There is no such Linux account", "create it with `sudo yubeosctl user add "+linuxUser+" --linux` first, or leave the field empty")
			return
		}
		req.LinuxUser = linuxUser
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	// PutAccount is an upsert (that is what an update needs): creating must refuse an existing name instead of quietly
	// rewriting its password.
	if _, exists, err := st.Account(r.Context(), req.Username); err != nil {
		s.writeAccountError(w, r, err)
		return
	} else if exists {
		problem.Write(w, r, http.StatusConflict, "conflict", "The account already exists",
			"use PATCH to change it, or pick another name")
		return
	}
	acct, err := st.PutAccount(r.Context(), identity.Account{Username: req.Username, Role: role, Enabled: true,
		Source: identity.SourceYubeos, LinuxUser: req.LinuxUser, PasswordHash: hash})
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	s.auditAccess(r, "user.create", acct.Username, map[string]any{"role": string(role), "linuxUser": acct.LinuxUser})
	writeJSON(w, http.StatusCreated, accountView{Account: acct, Groups: []string{}})
}

func (s *Server) usersUpdate(w http.ResponseWriter, r *http.Request) {
	st, ok := s.accountStore(w, r)
	if !ok {
		return
	}
	target := r.PathValue("username")
	var req struct {
		Role      *string `json:"role"`
		Enabled   *bool   `json:"enabled"`
		LinuxUser *string `json:"linuxUser"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	acct, found, err := st.Account(r.Context(), target)
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	if !found {
		problem.NotFound(w, r)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	next := acct
	if req.Role != nil {
		role := identity.Role(strings.TrimSpace(*req.Role))
		if role != identity.Admin && role != identity.User {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid role", "the role must be admin or user")
			return
		}
		next.Role = role
	}
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if req.LinuxUser != nil {
		linuxUser := strings.TrimSpace(*req.LinuxUser)
		if linuxUser != "" {
			if !identity.ValidUsername(linuxUser) {
				problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid Linux account", "the Linux account name is not valid")
				return
			}
			if _, err := user.Lookup(linuxUser); err != nil {
				problem.Write(w, r, http.StatusUnprocessableEntity, "no-linux-account", "There is no such Linux account",
					"create it with `sudo yubeosctl user add "+linuxUser+" --linux`, or leave the field empty")
				return
			}
		}
		next.LinuxUser = linuxUser
	}
	// Nobody may lock themselves out, and the installation always keeps one enabled administrator.
	if target == p.Username && (!next.Enabled || next.Role != identity.Admin) {
		problem.Write(w, r, http.StatusConflict, "self-mutation", "You cannot disable or demote your own account",
			"ask another administrator to change it")
		return
	}
	wasEnabledAdmin := acct.Role == identity.Admin && acct.Enabled
	if wasEnabledAdmin && (next.Role != identity.Admin || !next.Enabled) {
		others, err := s.otherEnabledAdmins(r, st, target)
		if err != nil {
			s.writeAccountError(w, r, err)
			return
		}
		if others == 0 {
			problem.Write(w, r, http.StatusConflict, "last-admin", "This is the last enabled administrator",
				"promote another account to administrator first")
			return
		}
	}
	updated, err := st.PutAccount(r.Context(), next)
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	if acct.Enabled && !updated.Enabled && s.opts.Auth != nil {
		_, _ = s.opts.Auth.Sessions.RevokeUser(r.Context(), target, "")
	}
	s.auditAccess(r, "user.update", target, map[string]any{"role": string(updated.Role), "enabled": updated.Enabled,
		"linuxUser": updated.LinuxUser})
	writeJSON(w, http.StatusOK, accountView{Account: updated, Groups: []string{}})
}

func (s *Server) usersPassword(w http.ResponseWriter, r *http.Request) {
	st, ok := s.accountStore(w, r)
	if !ok {
		return
	}
	target := r.PathValue("username")
	var req struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	acct, found, err := st.Account(r.Context(), target)
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	if !found {
		problem.NotFound(w, r)
		return
	}
	if acct.Source != identity.SourceYubeos {
		problem.Write(w, r, http.StatusConflict, "os-managed-account", "This password lives in the operating system",
			"change it with `sudo passwd "+target+"`, or create a Yubeos account")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	if err := st.SetPassword(r.Context(), target, hash); err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	if s.opts.Auth != nil {
		_, _ = s.opts.Auth.Sessions.RevokeUser(r.Context(), target, "")
		_ = s.opts.Auth.RevokeAllDevices(r.Context(), target, "password-reset")
	}
	s.auditAccess(r, "user.password.reset", target, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) usersDelete(w http.ResponseWriter, r *http.Request) {
	st, ok := s.accountStore(w, r)
	if !ok {
		return
	}
	target := r.PathValue("username")
	p, _ := PrincipalFrom(r.Context())
	if target == p.Username {
		problem.Write(w, r, http.StatusConflict, "self-mutation", "You cannot delete your own account",
			"ask another administrator to delete it")
		return
	}
	acct, found, err := st.Account(r.Context(), target)
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	if !found {
		problem.NotFound(w, r)
		return
	}
	if acct.Role == identity.Admin && acct.Enabled {
		others, err := s.otherEnabledAdmins(r, st, target)
		if err != nil {
			s.writeAccountError(w, r, err)
			return
		}
		if others == 0 {
			problem.Write(w, r, http.StatusConflict, "last-admin", "This is the last enabled administrator",
				"promote another account to administrator first")
			return
		}
	}
	if s.opts.Auth != nil {
		_, _ = s.opts.Auth.Sessions.RevokeUser(r.Context(), target, "")
	}
	if s.opts.Access != nil {
		if err := s.opts.Access.ForgetUser(r.Context(), target); err != nil {
			s.opts.Log.Warn("account deleted but its access rows were not", "user", target, "err", err)
		}
	}
	if err := st.RemoveAccount(r.Context(), target); err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	s.auditAccess(r, "user.delete", target, nil)
	w.WriteHeader(http.StatusNoContent)
}

// otherEnabledAdmins counts the enabled administrators other than skip.
func (s *Server) otherEnabledAdmins(r *http.Request, st identity.AccountStore, skip string) (int, error) {
	accts, err := st.Accounts(r.Context())
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range accts {
		if a.Username != skip && a.Enabled && a.Role == identity.Admin {
			n++
		}
	}
	return n, nil
}
