package api

import (
	"errors"
	"net/http"

	"github.com/serpis172/Yubeos/internal/problem"
	"github.com/serpis172/Yubeos/internal/shares"
)

// Sharing routes (docs/modules/storage.md §5, Phase 6): reading is available to users, changing is admin-only and
// applying writes the generated files through the privileged helper.
func (s *Server) registerShareRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/shares", s.require(RoleUser, s.sharesList))
	mux.Handle("POST /api/v1/shares", s.require(RoleAdmin, s.sharesCreate))
	mux.Handle("PUT /api/v1/shares/{id}", s.require(RoleAdmin, s.sharesUpdate))
	mux.Handle("DELETE /api/v1/shares/{id}", s.require(RoleAdmin, s.sharesDelete))
	mux.Handle("POST /api/v1/shares/apply", s.require(RoleAdmin, s.sharesApply))
	// An SMB password belongs to one person: everyone manages their OWN, nobody else's. From a remote address the
	// change needs a recent second factor, like other credential changes.
	mux.Handle("GET /api/v1/shares/smb-user", s.require(RoleUser, s.smbUserStatus))
	mux.Handle("PUT /api/v1/shares/smb-user", s.require(RoleUser, s.smbUserSetPassword, stepUpIfRemote()))
}

func (s *Server) smbUserStatus(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.sharesSvc(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	has, err := svc.HasSMBPassword(r.Context(), p.Username)
	if err != nil {
		s.writeSharesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": p.Username, "passwordSet": has})
}

func (s *Server) smbUserSetPassword(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.sharesSvc(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	if p.TokenID != "" {
		// An API token must not be able to create a login secret for the account it belongs to.
		problem.Forbidden(w, r, "an SMB password cannot be set with an API token; sign in with a session")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := svc.SetSMBPassword(r.Context(), p.Username, in.Password); err != nil {
		s.writeSharesError(w, r, err)
		return
	}
	s.opts.Log.Info("smb password set", "reqId", RequestID(r.Context()), "user", p.Username) // never the password
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) sharesSvc(w http.ResponseWriter, r *http.Request) (*shares.Service, bool) {
	if s.opts.Shares == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "shares-unavailable", "Sharing is not available", "")
		return nil, false
	}
	return s.opts.Shares, true
}

func (s *Server) writeSharesError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, shares.ErrInvalid):
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid share", err.Error())
	case errors.Is(err, shares.ErrExists):
		problem.Write(w, r, http.StatusConflict, "conflict", "Share name already used", "")
	case errors.Is(err, shares.ErrNotFound):
		problem.NotFound(w, r)
	case errors.Is(err, shares.ErrNoAccounts):
		problem.Write(w, r, http.StatusServiceUnavailable, "smb-accounts-unavailable", "SMB passwords cannot be managed here", "")
	default:
		s.opts.Log.Error("sharing failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Write(w, r, http.StatusInternalServerError, "shares-failed", "Sharing operation failed", err.Error())
	}
}

func (s *Server) sharesList(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.sharesSvc(w, r)
	if !ok {
		return
	}
	list, err := svc.List(r.Context())
	if err != nil {
		s.writeSharesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list, "drift": svc.Status(r.Context())})
}

func (s *Server) sharesCreate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.sharesSvc(w, r)
	if !ok {
		return
	}
	var in shares.Share
	if !decodeJSON(w, r, &in) {
		return
	}
	in.ID = ""
	out, err := svc.Save(r.Context(), in)
	if err != nil {
		s.writeSharesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) sharesUpdate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.sharesSvc(w, r)
	if !ok {
		return
	}
	var in shares.Share
	if !decodeJSON(w, r, &in) {
		return
	}
	in.ID = r.PathValue("id")
	out, err := svc.Save(r.Context(), in)
	if err != nil {
		s.writeSharesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) sharesDelete(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.sharesSvc(w, r)
	if !ok {
		return
	}
	if err := svc.Delete(r.Context(), r.PathValue("id")); err != nil {
		s.writeSharesError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) sharesApply(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.sharesSvc(w, r)
	if !ok {
		return
	}
	if err := svc.Apply(r.Context()); err != nil {
		s.opts.Log.Warn("apply shares failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Write(w, r, http.StatusBadGateway, "apply-failed", "Could not apply the configuration", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"drift": svc.Status(r.Context())})
}
