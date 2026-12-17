package api

import (
	"errors"
	"net/http"
	"os/user"
	"strings"

	"github.com/serpis172/Yubeos/internal/auth"
	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/linuxacct"
	"github.com/serpis172/Yubeos/internal/problem"
)

// Yubeos accounts (docs/AUTHENTICATION.md §9, docs/modules/access.md §6): an administrator creates, promotes, disables,
// re-enables, resets the password of and deletes accounts without touching the machine. An account whose credentials
// live here is `yubeos`; one created with `yubeosctl user add` keeps its OS password and is `linux`. Both types may map
// a Linux account (`linuxUser`) for the terminal and SMB, or have Yubeos create it (`createLinux`, through the
// yubeos-userd account service).
func (s *Server) registerUserRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/users", s.require(RoleAdmin, s.usersList))
	mux.Handle("POST /api/v1/users", s.require(RoleAdmin, s.usersCreate, stepUp()))
	mux.Handle("PATCH /api/v1/users/{username}", s.require(RoleAdmin, s.usersUpdate, stepUp()))
	mux.Handle("PUT /api/v1/users/{username}/password", s.require(RoleAdmin, s.usersPassword, stepUp()))
	mux.Handle("DELETE /api/v1/users/{username}", s.require(RoleAdmin, s.usersDelete, stepUp()))
	// A Linux account Yubeos created whose Yubeos row does not exist (the state the create form reports as
	// linux-account-orphaned) is removed here, and only here: no Yubeos account maps it.
	mux.Handle("DELETE /api/v1/linux-accounts/{account}", s.require(RoleAdmin, s.linuxAccountsDelete, stepUp()))
}

// accountView is an account plus the Yubeos groups it is in and, for a mapped one, what this machine says about its
// Linux account: the supplementary group ids it cannot resolve and whether its Yubeos group disagrees with the role.
type accountView struct {
	identity.Account
	Groups []string `json:"groups"`
	// UnresolvedGroups are supplementary Linux group ids with no name on this machine (a group removed while its
	// members kept the gid): linuxacct.SetRole refuses to rewrite the list, so a role change fails until it is repaired.
	UnresolvedGroups []string `json:"unresolvedGroups,omitempty"`
	// LinuxRoleMismatch is true when the mapped Linux account is not in the Yubeos group the stored role needs: the
	// state a role change whose `usermod` failed leaves behind, which PATCHing the same role again repairs.
	LinuxRoleMismatch bool `json:"linuxRoleMismatch,omitempty"`
}

// lookupLinuxAccount reads a mapped account's Linux groups (the daemon only reads /etc/passwd and /etc/group; the
// account service is what writes). A variable so a test can describe an account without owning it on the machine.
var lookupLinuxAccount = linuxacct.LookupAccount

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
	case errors.Is(err, auth.ErrBreachedPassword):
		problem.Write(w, r, http.StatusUnprocessableEntity, "breached-password", "This password appears in a data breach",
			"choose a password that is not in a public breach corpus")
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
	mapped := map[string]bool{}
	for _, a := range accts {
		g := groups[a.Username]
		if g == nil {
			g = []string{}
		}
		v := accountView{Account: a, Groups: g}
		if a.LinuxUser != "" {
			mapped[a.LinuxUser] = true
			// One lookup per mapped account: the page shows the Linux state next to the row, so a change that will
			// fail (or already half-failed) is visible before the administrator submits the form again.
			if linux, ok := lookupLinuxAccount(a.LinuxUser); ok {
				v.UnresolvedGroups = linux.UnresolvedGroups
				v.LinuxRoleMismatch = !linuxacct.RoleAligned(linux, a.Role == identity.Admin,
					s.opts.Config.Auth.AdminGroup, s.opts.Config.Auth.UserGroup)
			}
		}
		out = append(out, v)
	}
	// Accounts Yubeos created that no row maps: an orphaned creation, which the page offers to map or remove instead of
	// leaving it to a shell.
	unmapped := []string{}
	if s.opts.LinuxUsers != nil {
		if names, err := s.opts.LinuxUsers.List(r.Context()); err != nil {
			s.opts.Log.Warn("cannot list the Linux accounts Yubeos created", "err", err)
		} else {
			for _, n := range names {
				if !mapped[n] {
					unmapped = append(unmapped, n)
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "unmappedLinux": unmapped})
}

func (s *Server) usersCreate(w http.ResponseWriter, r *http.Request) {
	st, ok := s.accountStore(w, r)
	if !ok {
		return
	}
	var req struct {
		Username    string `json:"username"`
		Role        string `json:"role"`
		Password    string `json:"password"`
		LinuxUser   string `json:"linuxUser"`
		CreateLinux bool   `json:"createLinux"`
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
	if req.CreateLinux && strings.TrimSpace(req.LinuxUser) != "" {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Choose one Linux account",
			"leave the field empty to create an account named like the Yubeos one, or name an existing account without ticking the create box")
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
	// PutAccount is an upsert (that is what an update needs): creating must refuse an existing name instead of quietly
	// rewriting its password. Checked before anything is created on the machine, so a conflict leaves nothing behind.
	if _, exists, err := st.Account(r.Context(), req.Username); err != nil {
		s.writeAccountError(w, r, err)
		return
	} else if exists {
		problem.Write(w, r, http.StatusConflict, "conflict", "The account already exists",
			"use PATCH to change it, or pick another name")
		return
	}
	// Hashing first keeps the window between creating the Linux account and storing the row as small as it can be.
	if err := s.opts.Auth.CheckNewPassword(r.Context(), req.Password); err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	if req.CreateLinux {
		if !s.createLinuxAccount(w, r, req.Username, role == identity.Admin) {
			return
		}
		req.LinuxUser = req.Username
	}
	acct, err := st.PutAccount(r.Context(), identity.Account{Username: req.Username, Role: role, Enabled: true,
		Source: identity.SourceYubeos, LinuxUser: req.LinuxUser, PasswordHash: hash})
	if err != nil {
		if req.CreateLinux {
			s.linuxAccountOrphaned(w, r, req.Username, err)
			return
		}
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
		Role        *string `json:"role"`
		Enabled     *bool   `json:"enabled"`
		LinuxUser   *string `json:"linuxUser"`
		CreateLinux bool    `json:"createLinux"`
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
	if req.CreateLinux {
		if next.LinuxUser != "" {
			problem.Write(w, r, http.StatusConflict, "already-mapped", "This account already runs as a Linux account",
				"it runs as "+next.LinuxUser+"; change or clear that mapping instead")
			return
		}
		if req.LinuxUser != nil {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Choose one Linux account",
				"clear the field to create an account named like the Yubeos one")
			return
		}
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
	// Only once every refusal is behind us: an account that is not going to be stored must not be created on the
	// machine either.
	if req.CreateLinux {
		if !s.createLinuxAccount(w, r, target, next.Role == identity.Admin) {
			return
		}
		next.LinuxUser = target
	}
	updated, err := st.PutAccount(r.Context(), next)
	if err != nil {
		if req.CreateLinux {
			s.linuxAccountOrphaned(w, r, target, err)
			return
		}
		s.writeAccountError(w, r, err)
		return
	}
	if acct.Enabled && !updated.Enabled && s.opts.Auth != nil {
		_, _ = s.opts.Auth.Sessions.RevokeUser(r.Context(), target, "")
	}
	s.auditAccess(r, "user.update", target, map[string]any{"role": string(updated.Role), "enabled": updated.Enabled,
		"linuxUser": updated.LinuxUser})
	// The Linux identity follows the role: without this the row would say administrator while the terminal and SMB keep
	// the ordinary group. Runs after the row is stored, so a failure here is reported and can simply be retried.
	if req.Role != nil && updated.LinuxUser != "" && s.opts.LinuxUsers != nil {
		if err := s.opts.LinuxUsers.SetRole(r.Context(), updated.LinuxUser, updated.Role == identity.Admin); err != nil {
			s.opts.Log.Error("the Linux group was not aligned with the role", "reqId", RequestID(r.Context()),
				"user", target, "err", err)
			problem.Write(w, r, http.StatusBadGateway, "linux-group-failed",
				"The role was saved but the Linux group was not updated",
				"the account is now "+string(updated.Role)+" in Yubeos, but its Linux identity keeps the previous group: retry the change, or fix it with usermod. The error was: "+err.Error())
			return
		}
	}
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
	if err := s.opts.Auth.CheckNewPassword(r.Context(), req.Password); err != nil {
		s.writeAccountError(w, r, err)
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

// createLinuxAccount asks yubeos-userd for the Linux account behind a Yubeos account (docs/modules/access.md §6).
// Nothing is stored when it fails: the form answers with the helper's reason, because it is something the administrator
// can act on (the name is taken, the service is not running, useradd refuses the name). admin picks the Yubeos group the
// account joins, so its Linux identity has the role the form chose.
func (s *Server) createLinuxAccount(w http.ResponseWriter, r *http.Request, name string, admin bool) bool {
	if !identity.ValidLinuxName(name) {
		problem.Write(w, r, http.StatusUnprocessableEntity, "linux-account-refused", "The Linux account was refused",
			"a Linux account name is 1..32 characters: lowercase letters, digits, '-' or '_', starting with a letter or '_' (the Yubeos name has no dots here); map an existing account instead")
		return false
	}
	if s.opts.LinuxUsers == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "linux-accounts-unavailable",
			"Linux accounts cannot be created here", "the daemon has no account service configured")
		return false
	}
	if err := s.opts.LinuxUsers.Create(r.Context(), name, admin); err != nil {
		if errors.Is(err, identity.ErrInvalid) {
			problem.Write(w, r, http.StatusUnprocessableEntity, "linux-account-refused",
				"The Linux account was refused", err.Error())
			return false
		}
		s.opts.Log.Error("linux account creation failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Write(w, r, http.StatusBadGateway, "linux-account-failed",
			"The Linux account could not be created", err.Error())
		return false
	}
	return true
}

// linuxAccountsDelete removes a Linux account Yubeos created and no Yubeos account maps. An account some row still uses
// is refused: deleting it would break that account's terminal and SMB, and clearing the mapping is the deliberate step.
func (s *Server) linuxAccountsDelete(w http.ResponseWriter, r *http.Request) {
	st, ok := s.accountStore(w, r)
	if !ok {
		return
	}
	name := r.PathValue("account")
	if !identity.ValidLinuxName(name) {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid Linux account", "the Linux account name is not valid")
		return
	}
	if s.opts.LinuxUsers == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "linux-accounts-unavailable",
			"Linux accounts cannot be managed here", "the daemon has no account service configured")
		return
	}
	accts, err := st.Accounts(r.Context())
	if err != nil {
		s.writeAccountError(w, r, err)
		return
	}
	for _, a := range accts {
		if a.LinuxUser == name {
			problem.Write(w, r, http.StatusConflict, "linux-account-in-use", "This Linux account is mapped",
				"the Yubeos account "+a.Username+" runs as it: clear that mapping first")
			return
		}
	}
	if err := s.opts.LinuxUsers.Remove(r.Context(), name); err != nil {
		if errors.Is(err, identity.ErrInvalid) {
			problem.Write(w, r, http.StatusUnprocessableEntity, "linux-account-refused",
				"The Linux account was not removed", err.Error())
			return
		}
		s.opts.Log.Error("linux account removal failed", "reqId", RequestID(r.Context()), "user", name, "err", err)
		problem.Write(w, r, http.StatusBadGateway, "linux-account-failed",
			"The Linux account could not be removed", err.Error())
		return
	}
	s.auditAccess(r, "linux_account.delete", name, nil)
	w.WriteHeader(http.StatusNoContent)
}

// linuxAccountOrphaned answers the one failure that spans two write paths: the Linux account now exists, the Yubeos
// row does not. Saying so is what makes the next step the administrator can take obvious — submitting the form again
// reuses the account (the account service only adopts the accounts it created itself) and stores the row.
func (s *Server) linuxAccountOrphaned(w http.ResponseWriter, r *http.Request, name string, err error) {
	s.opts.Log.Error("linux account created but the Yubeos account was not saved", "reqId", RequestID(r.Context()),
		"user", name, "err", err)
	problem.Write(w, r, http.StatusInternalServerError, "linux-account-orphaned",
		"The Linux account was created but the Yubeos account was not saved",
		"the Linux account "+name+" exists on this machine and no Yubeos account maps it: submit the form again to reuse it, or map it from another account. The error was: "+err.Error())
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
