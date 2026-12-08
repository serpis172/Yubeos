package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/serpis172/Yubeos/internal/problem"
	"github.com/serpis172/Yubeos/internal/repopapers"
)

// Repo-Papers routes (docs/modules/repo-papers.md, Phase 8). Reading needs a user session; topics and refreshes are
// admin-only; saved/hidden state is per user.
func (s *Server) registerRepoPapersRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/repopapers/repos", s.require(RoleUser, s.rpRepos))
	mux.Handle("GET /api/v1/repopapers/papers", s.require(RoleUser, s.rpPapers))
	mux.Handle("GET /api/v1/repopapers/topics", s.require(RoleUser, s.rpTopics))
	mux.Handle("POST /api/v1/repopapers/topics", s.require(RoleAdmin, s.rpCreateTopic))
	mux.Handle("PUT /api/v1/repopapers/topics/{id}", s.require(RoleAdmin, s.rpUpdateTopic))
	mux.Handle("DELETE /api/v1/repopapers/topics/{id}", s.require(RoleAdmin, s.rpDeleteTopic))
	mux.Handle("POST /api/v1/repopapers/refresh", s.require(RoleAdmin, s.rpRefresh))
	mux.Handle("GET /api/v1/repopapers/state", s.require(RoleUser, s.rpState))
	mux.Handle("PUT /api/v1/repopapers/state", s.require(RoleUser, s.rpSetState))
	mux.Handle("GET /api/v1/repopapers/sources", s.require(RoleAdmin, s.rpSources))
	mux.Handle("PATCH /api/v1/repopapers/sources", s.require(RoleAdmin, s.rpSetSource))
	// The personal library is per account and private: every route acts on the caller's own items only.
	mux.Handle("GET /api/v1/repopapers/library", s.require(RoleUser, s.rpLibrary))
	mux.Handle("POST /api/v1/repopapers/library", s.require(RoleUser, s.rpLibraryAdd))
	mux.Handle("PUT /api/v1/repopapers/library/{id}", s.require(RoleUser, s.rpLibraryUpdate))
	mux.Handle("DELETE /api/v1/repopapers/library/{id}", s.require(RoleUser, s.rpLibraryDelete))
}

func (s *Server) rpLibrary(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	q := r.URL.Query()
	items, err := svc.Library(r.Context(), p.Username, q.Get("q"), q.Get("tag"), q.Get("sort"))
	if err != nil {
		s.writeRPError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) rpLibraryAdd(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	var in repopapers.LibraryItem
	if !decodeJSON(w, r, &in) {
		return
	}
	it, err := svc.AddLibraryItem(r.Context(), p.Username, in)
	if err != nil {
		s.writeRPError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, it)
}

func (s *Server) rpLibraryUpdate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid item id", "the id must be a positive number")
		return
	}
	var in repopapers.LibraryItem
	if !decodeJSON(w, r, &in) {
		return
	}
	in.ID = id
	it, err := svc.UpdateLibraryItem(r.Context(), p.Username, in)
	if err != nil {
		s.writeRPError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *Server) rpLibraryDelete(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid item id", "the id must be a positive number")
		return
	}
	if err := svc.DeleteLibraryItem(r.Context(), p.Username, id); err != nil {
		s.writeRPError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) rp(w http.ResponseWriter, r *http.Request) (*repopapers.Service, bool) {
	if s.opts.RepoPapers == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "repopapers-unavailable", "Repo-Papers is not available", "")
		return nil, false
	}
	return s.opts.RepoPapers, true
}

func (s *Server) writeRPError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, repopapers.ErrInvalid):
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid request", err.Error())
	case errors.Is(err, repopapers.ErrNotFound):
		problem.NotFound(w, r)
	default:
		s.opts.Log.Error("repo-papers failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Write(w, r, http.StatusBadGateway, "source-failed", "Source request failed", err.Error())
	}
}

func (s *Server) rpRepos(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	q := r.URL.Query()
	items, at, err := svc.Repos(r.Context(), q.Get("window"), q.Get("topic"), q.Get("sort"))
	if err != nil {
		s.writeRPError(w, r, err)
		return
	}
	state, _ := svc.State(r.Context(), p.Username)
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "updatedAt": at, "state": state})
}

func (s *Server) rpPapers(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	q := r.URL.Query()
	items, at, err := svc.Papers(r.Context(), q.Get("window"), q.Get("topic"), q.Get("sort"))
	if err != nil {
		s.writeRPError(w, r, err)
		return
	}
	state, _ := svc.State(r.Context(), p.Username)
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "updatedAt": at, "state": state})
}

func (s *Server) rpTopics(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	list, err := svc.Topics(r.Context())
	if err != nil {
		s.writeRPError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (s *Server) rpCreateTopic(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	var t repopapers.Topic
	if !decodeJSON(w, r, &t) {
		return
	}
	out, err := svc.PutTopic(r.Context(), t)
	if err != nil {
		s.writeRPError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) rpUpdateTopic(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	var t repopapers.Topic
	if !decodeJSON(w, r, &t) {
		return
	}
	t.ID = r.PathValue("id")
	out, err := svc.PutTopic(r.Context(), t)
	if err != nil {
		s.writeRPError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) rpDeleteTopic(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	if err := svc.DeleteTopic(r.Context(), r.PathValue("id")); err != nil {
		s.writeRPError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) rpRefresh(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	if err := svc.Refresh(r.Context()); err != nil {
		// Sources may fail individually: the cached lists stay available, which the UI shows as "offline".
		s.opts.Log.Warn("repo-papers refresh incomplete", "reqId", RequestID(r.Context()), "err", err)
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": false, "error": err.Error(), "sources": svc.SourceList(r.Context())})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "sources": svc.SourceList(r.Context())})
}

func (s *Server) rpState(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	state, err := svc.State(r.Context(), p.Username)
	if err != nil {
		s.writeRPError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": state})
}

func (s *Server) rpSetState(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	var req struct {
		ItemID string `json:"itemId"`
		State  string `json:"state"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := svc.SetState(r.Context(), p.Username, req.ItemID, req.State); err != nil {
		s.writeRPError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) rpSources(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": svc.SourceList(r.Context())})
}

// rpSetSource turns one source on or off (admin). The change applies to the next refresh; cached items stay.
func (s *Server) rpSetSource(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.rp(w, r)
	if !ok {
		return
	}
	var req struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := svc.SetSourceEnabled(r.Context(), req.Name, req.Enabled); err != nil {
		s.writeRPError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": svc.SourceList(r.Context())})
}
