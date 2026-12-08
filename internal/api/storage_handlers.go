package api

import (
	"errors"
	"net/http"

	"github.com/serpis172/Yubeos/internal/problem"
	"github.com/serpis172/Yubeos/internal/storage"
)

// Disk Manager routes (docs/modules/storage.md, Phase 5). Writes are admin-only, destructive operations also need a
// recent step-up, and pool creation always goes through a dry-run plan.
func (s *Server) registerStorageRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/storage/capabilities", s.require(RoleUser, s.storageCaps))
	mux.Handle("GET /api/v1/storage/disks", s.require(RoleUser, s.storageDisks))
	mux.Handle("PUT /api/v1/storage/disks/{id}", s.require(RoleAdmin, s.storageSetDiskMeta))
	mux.Handle("GET /api/v1/storage/pools", s.require(RoleUser, s.storagePools))
	mux.Handle("GET /api/v1/storage/pools/{name}/datasets", s.require(RoleUser, s.storageDatasets))
	mux.Handle("POST /api/v1/storage/pools/plan", s.require(RoleAdmin, s.storagePlanPool))
	mux.Handle("POST /api/v1/storage/pools", s.require(RoleAdmin, s.storageCreatePool, stepUp()))
	mux.Handle("POST /api/v1/storage/pools/{name}/scrub", s.require(RoleAdmin, s.storageScrub))
	mux.Handle("DELETE /api/v1/storage/pools/{name}", s.require(RoleAdmin, s.storageDestroyPool, stepUp()))
	mux.Handle("POST /api/v1/storage/pools/{name}/export", s.require(RoleAdmin, s.storageExportPool, stepUp()))
}

func (s *Server) storageSvc(w http.ResponseWriter, r *http.Request) (*storage.Service, bool) {
	if s.opts.Storage == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "storage-unavailable", "Disk Manager is not available", "")
		return nil, false
	}
	return s.opts.Storage, true
}

func (s *Server) writeStorageError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, storage.ErrNotFound):
		problem.NotFound(w, r)
	case errors.Is(err, storage.ErrInvalid), errors.Is(err, storage.ErrUnsafeDisk):
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Request rejected", err.Error())
	case errors.Is(err, storage.ErrPlanInvalid):
		problem.Write(w, r, http.StatusConflict, "plan-expired", "The plan expired or the disks changed",
			"review the inventory and plan the operation again")
	case errors.Is(err, storage.ErrNotSupported):
		problem.Write(w, r, http.StatusNotImplemented, "not-supported", "Not supported by this backend", "")
	default:
		s.opts.Log.Error("storage operation failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Write(w, r, http.StatusInternalServerError, "storage-failed", "Storage operation failed", err.Error())
	}
}

func (s *Server) storageCaps(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, svc.Capabilities(r.Context()))
}

func (s *Server) storageDisks(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	disks, err := svc.Disks(r.Context())
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": disks})
}

func (s *Server) storageSetDiskMeta(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var req struct {
		Alias string   `json:"alias"`
		Tags  []string `json:"tags"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	meta, err := svc.SetMeta(r.Context(), r.PathValue("id"), storage.Meta{Alias: req.Alias, Tags: req.Tags})
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

// poolHidden reports whether a tag hides a pool from the caller (`noPool1`, docs/modules/access.md §4.1).
func (s *Server) poolHidden(r *http.Request, pool string) bool {
	p, ok := PrincipalFrom(r.Context())
	if !ok || s.opts.Access == nil {
		return false
	}
	return s.opts.Access.PoolHidden(r.Context(), p.Username, string(p.Role), pool)
}

func (s *Server) storagePools(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	pools, err := svc.Pools(r.Context())
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	visible := make([]storage.Pool, 0, len(pools))
	for _, p := range pools {
		if !s.poolHidden(r, p.Name) {
			visible = append(visible, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": visible})
}

func (s *Server) storageDatasets(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if s.poolHidden(r, name) {
		problem.NotFound(w, r) // same answer as a missing pool: no existence oracle
		return
	}
	list, err := svc.Datasets(r.Context(), name)
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (s *Server) storagePlanPool(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var spec storage.PoolSpec
	if !decodeJSON(w, r, &spec) {
		return
	}
	plan, err := svc.PlanPool(r.Context(), spec)
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) storageCreatePool(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var req struct {
		PlanID string `json:"planId"`
		Name   string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	plan, err := svc.CreatePool(r.Context(), req.PlanID, req.Name)
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.opts.Log.Info("pool created", "user", p.Username, "pool", plan.PoolName, "command", plan.Command, "reqId", RequestID(r.Context()))
	writeJSON(w, http.StatusCreated, plan)
}

func (s *Server) storageScrub(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var req struct {
		Op string `json:"op"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Op == "" {
		req.Op = "start"
	}
	if err := svc.Scrub(r.Context(), r.PathValue("name"), req.Op); err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// storageExportPool unmounts a pool after the operator typed its name. It never deletes data: the disks keep it for a
// later `zpool import`.
func (s *Server) storageExportPool(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	if err := svc.ExportPool(r.Context(), name, req.Name); err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	s.auditAccess(r, "storage.pool.export", name, nil)
	s.opts.Log.Warn("pool exported", "user", p.Username, "pool", name, "reqId", RequestID(r.Context()))
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) storageDestroyPool(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if err := svc.DestroyPool(r.Context(), name, r.URL.Query().Get("name")); err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	s.opts.Log.Warn("pool destroyed", "user", p.Username, "pool", name, "reqId", RequestID(r.Context()))
	w.WriteHeader(http.StatusNoContent)
}
