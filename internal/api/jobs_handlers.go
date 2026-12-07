package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/serpis172/Yubeos/internal/jobs"
	"github.com/serpis172/Yubeos/internal/problem"
)

// Job routes (docs/API.md §2): the registry that makes long-running work observable. Reading and cancelling are
// admin-only: a job names the actor, the dataset and the command it ran, which is administrator material.
func (s *Server) registerJobRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/jobs", s.require(RoleAdmin, s.jobsList))
	mux.Handle("GET /api/v1/jobs/{id}", s.require(RoleAdmin, s.jobsGet))
	mux.Handle("POST /api/v1/jobs/{id}/cancel", s.require(RoleAdmin, s.jobsCancel))
}

func (s *Server) jobSvc(w http.ResponseWriter, r *http.Request) (*jobs.Service, bool) {
	if s.opts.Jobs == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "jobs-unavailable", "The job registry is not available", "")
		return nil, false
	}
	return s.opts.Jobs, true
}

func (s *Server) jobsList(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.jobSvc(w, r)
	if !ok {
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid limit", "limit is between 1 and 200")
			return
		}
		limit = n
	}
	list, err := svc.List(r.Context(), r.URL.Query().Get("state"), limit)
	if err != nil {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid job filter", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (s *Server) jobsGet(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.jobSvc(w, r)
	if !ok {
		return
	}
	job, err := svc.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, jobs.ErrNotFound) {
		problem.NotFound(w, r)
		return
	}
	if err != nil {
		problem.Internal(w, r)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) jobsCancel(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.jobSvc(w, r)
	if !ok {
		return
	}
	job, err := svc.Cancel(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		problem.NotFound(w, r)
		return
	case errors.Is(err, jobs.ErrNotCancellable):
		problem.Write(w, r, http.StatusConflict, "job-finished", "The job already finished", "")
		return
	case err != nil:
		problem.Internal(w, r)
		return
	}
	s.auditAccess(r, "job.cancel", job.ID, map[string]any{"kind": job.Kind})
	writeJSON(w, http.StatusOK, job)
}
