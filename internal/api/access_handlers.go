package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/serpis172/Yubeos/internal/access"
	"github.com/serpis172/Yubeos/internal/audit"
	"github.com/serpis172/Yubeos/internal/files"
	"github.com/serpis172/Yubeos/internal/problem"
)

// Access management (docs/modules/access.md): the administrator assigns Yubeos users and groups a level on a file root
// or on any folder inside it. Every route is admin-only and every change needs a recent second factor.
func (s *Server) registerAccessRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/access", s.require(RoleAdmin, s.accessOverview))
	mux.Handle("POST /api/v1/access/groups", s.require(RoleAdmin, s.accessCreateGroup, stepUp()))
	mux.Handle("DELETE /api/v1/access/groups/{name}", s.require(RoleAdmin, s.accessDeleteGroup, stepUp()))
	mux.Handle("PUT /api/v1/access/groups/{name}/members/{user}", s.require(RoleAdmin, s.accessAddMember, stepUp()))
	mux.Handle("DELETE /api/v1/access/groups/{name}/members/{user}", s.require(RoleAdmin, s.accessRemoveMember, stepUp()))
	mux.Handle("PUT /api/v1/access/rules", s.require(RoleAdmin, s.accessSetRule, stepUp()))
	mux.Handle("DELETE /api/v1/access/rules/{id}", s.require(RoleAdmin, s.accessDeleteRule, stepUp()))
	mux.Handle("PUT /api/v1/access/modules", s.require(RoleAdmin, s.accessSetDenials, stepUp()))
	mux.Handle("PUT /api/v1/access/tags", s.require(RoleAdmin, s.accessSetTags, stepUp()))
}

func (s *Server) accessSvc(w http.ResponseWriter, r *http.Request) (*access.Policy, bool) {
	if s.opts.Access == nil || s.opts.Access.Store == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "access-unavailable", "Access management is not available",
			"the daemon has no database to store groups and rules")
		return nil, false
	}
	return s.opts.Access, true
}

func (s *Server) writeAccessError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, access.ErrInvalid):
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid access setting", err.Error())
	case errors.Is(err, access.ErrNotFound):
		problem.NotFound(w, r)
	case errors.Is(err, access.ErrConflict):
		problem.Write(w, r, http.StatusConflict, "conflict", "Already exists", err.Error())
	default:
		s.opts.Log.Error("access operation failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
	}
}

func (s *Server) auditAccess(r *http.Request, action, target string, params map[string]any) {
	if s.opts.Audit == nil {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	_ = s.opts.Audit.Append(r.Context(), audit.Entry{Actor: p.Username, Role: string(p.Role), ReqID: RequestID(r.Context()),
		Action: action, Target: target, Params: params, Result: audit.OK})
}

// accessOverview is everything the Access page renders: accounts with their groups, the groups, every configured root
// and every rule. The rules name roots by path so the page can show them even when the caller's root ids differ.
func (s *Server) accessOverview(w http.ResponseWriter, r *http.Request) {
	pol, ok := s.accessSvc(w, r)
	if !ok {
		return
	}
	users, err := pol.Store.Users(r.Context())
	if err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	groups, err := pol.Store.Groups(r.Context())
	if err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	rules, err := pol.Store.Rules(r.Context())
	if err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	access.SortRules(rules)
	denials, err := pol.Store.Denials(r.Context())
	if err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	tags, err := pol.Store.Tags(r.Context())
	if err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	roots := []files.Root{}
	if s.opts.Files != nil {
		p, _ := PrincipalFrom(r.Context())
		roots = s.opts.Files.Roots(files.Access{User: p.Username, Admin: true})
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users, "groups": groups, "roots": roots, "rules": rules,
		"modules": access.Modules, "denials": denials, "tags": tags})
}

// accessSetDenials replaces the modules an account or group may not use. The administrator role is not affected.
func (s *Server) accessSetDenials(w http.ResponseWriter, r *http.Request) {
	pol, ok := s.accessSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		SubjectKind string   `json:"subjectKind"`
		Subject     string   `json:"subject"`
		Denied      []string `json:"denied"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := pol.Store.SetDenials(r.Context(), in.SubjectKind, in.Subject, in.Denied); err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	pol.Invalidate()
	s.auditAccess(r, "access.modules.set", in.Subject, map[string]any{"subjectKind": in.SubjectKind, "denied": in.Denied})
	w.WriteHeader(http.StatusNoContent)
}

// accessSetTags replaces the tags of an account or group.
func (s *Server) accessSetTags(w http.ResponseWriter, r *http.Request) {
	pol, ok := s.accessSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		SubjectKind string   `json:"subjectKind"`
		Subject     string   `json:"subject"`
		Tags        []string `json:"tags"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := pol.Store.SetTags(r.Context(), in.SubjectKind, in.Subject, in.Tags); err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	pol.Invalidate()
	s.auditAccess(r, "access.tags.set", in.Subject, map[string]any{"subjectKind": in.SubjectKind, "tags": in.Tags})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) accessCreateGroup(w http.ResponseWriter, r *http.Request) {
	pol, ok := s.accessSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	g, err := pol.Store.CreateGroup(r.Context(), in.Name, in.Description)
	if err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	pol.Invalidate()
	s.auditAccess(r, "access.group.create", g.Name, nil)
	writeJSON(w, http.StatusCreated, g)
}

func (s *Server) accessDeleteGroup(w http.ResponseWriter, r *http.Request) {
	pol, ok := s.accessSvc(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if err := pol.Store.DeleteGroup(r.Context(), name); err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	pol.Invalidate()
	s.auditAccess(r, "access.group.delete", name, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) accessAddMember(w http.ResponseWriter, r *http.Request) {
	pol, ok := s.accessSvc(w, r)
	if !ok {
		return
	}
	group, user := r.PathValue("name"), r.PathValue("user")
	if err := pol.Store.AddMember(r.Context(), group, user); err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	pol.Invalidate()
	s.auditAccess(r, "access.group.member.add", group, map[string]any{"user": user})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) accessRemoveMember(w http.ResponseWriter, r *http.Request) {
	pol, ok := s.accessSvc(w, r)
	if !ok {
		return
	}
	group, user := r.PathValue("name"), r.PathValue("user")
	if err := pol.Store.RemoveMember(r.Context(), group, user); err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	pol.Invalidate()
	s.auditAccess(r, "access.group.member.remove", group, map[string]any{"user": user})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) accessSetRule(w http.ResponseWriter, r *http.Request) {
	pol, ok := s.accessSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		Root        string      `json:"root"`
		Path        string      `json:"path"`
		SubjectKind string      `json:"subjectKind"`
		Subject     string      `json:"subject"`
		Level       files.Level `json:"level"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	rule, err := pol.Store.SetRule(r.Context(), access.Rule{Root: in.Root, Path: in.Path, SubjectKind: in.SubjectKind,
		Subject: in.Subject, Level: in.Level})
	if err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	pol.Invalidate()
	s.auditAccess(r, "access.rule.set", rule.Root, map[string]any{"path": rule.Path, "subjectKind": rule.SubjectKind,
		"subject": rule.Subject, "level": rule.Level.String()})
	writeJSON(w, http.StatusOK, rule)
}

func (s *Server) accessDeleteRule(w http.ResponseWriter, r *http.Request) {
	pol, ok := s.accessSvc(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid rule id", "the id must be a positive number")
		return
	}
	if err := pol.Store.DeleteRule(r.Context(), id); err != nil {
		s.writeAccessError(w, r, err)
		return
	}
	pol.Invalidate()
	s.auditAccess(r, "access.rule.delete", strconv.FormatInt(id, 10), nil)
	w.WriteHeader(http.StatusNoContent)
}
