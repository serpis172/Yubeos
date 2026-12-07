package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/serpis172/Yubeos/internal/jobs"
	"github.com/serpis172/Yubeos/internal/problem"
	"github.com/serpis172/Yubeos/internal/storage"
)

// Datasets, snapshots and their retention (docs/ROADMAP.md Item 6). Datasets are addressed in the body or the query
// string, never in a path segment: a ZFS name contains a slash and Go's router matches one segment per {name}.
// Destructive actions need a typed name and a recent step-up; a policy change is a setting and needs the step-up only.
func (s *Server) registerDatasetRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/storage/datasets", s.require(RoleAdmin, s.storageDatasetCreate))
	mux.Handle("PATCH /api/v1/storage/datasets", s.require(RoleAdmin, s.storageDatasetSet))
	mux.Handle("POST /api/v1/storage/datasets/rename", s.require(RoleAdmin, s.storageDatasetRename, stepUp()))
	mux.Handle("DELETE /api/v1/storage/datasets", s.require(RoleAdmin, s.storageDatasetDestroy, stepUp()))
	mux.Handle("GET /api/v1/storage/snapshots", s.require(RoleUser, s.storageSnapshots))
	mux.Handle("POST /api/v1/storage/snapshots", s.require(RoleAdmin, s.storageSnapshotCreate))
	mux.Handle("POST /api/v1/storage/snapshots/destroy", s.require(RoleAdmin, s.storageSnapshotDestroy, stepUp()))
	mux.Handle("POST /api/v1/storage/snapshots/rollback", s.require(RoleAdmin, s.storageSnapshotRollback, stepUp()))
	// Browsing a snapshot and restoring one file out of it: a diff lists every path, so it is admin-only too.
	mux.Handle("GET /api/v1/storage/snapshots/diff", s.require(RoleAdmin, s.storageSnapshotDiff))
	mux.Handle("POST /api/v1/storage/snapshots/restore-file", s.require(RoleAdmin, s.storageSnapshotRestoreFile, stepUp()))
	mux.Handle("GET /api/v1/storage/policies", s.require(RoleUser, s.storagePolicies))
	mux.Handle("PUT /api/v1/storage/policies", s.require(RoleAdmin, s.storagePolicyPut, stepUp()))
	mux.Handle("DELETE /api/v1/storage/policies", s.require(RoleAdmin, s.storagePolicyDelete, stepUp()))
	// Applying every policy can create and prune many snapshots: it runs as a job so the page can follow it and cancel it.
	mux.Handle("POST /api/v1/storage/policies/apply", s.require(RoleAdmin, s.storagePoliciesApply, stepUp()))
}

func (s *Server) storageDatasetCreate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var in storage.DatasetCreate
	if !decodeJSON(w, r, &in) {
		return
	}
	ds, err := svc.CreateDataset(r.Context(), in)
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.dataset.create", ds.Name, map[string]any{"quotaBytes": in.QuotaBytes, "compression": in.Compression})
	writeJSON(w, http.StatusCreated, ds)
}

func (s *Server) storageDatasetSet(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var in storage.DatasetSet
	if !decodeJSON(w, r, &in) {
		return
	}
	ds, err := svc.SetDataset(r.Context(), in)
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.dataset.set", ds.Name, map[string]any{"quotaBytes": in.QuotaBytes, "compression": in.Compression})
	writeJSON(w, http.StatusOK, ds)
}

func (s *Server) storageDatasetRename(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		From  string `json:"from"`
		To    string `json:"to"`
		Typed string `json:"typed"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := svc.RenameDataset(r.Context(), in.From, in.To, in.Typed); err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.dataset.rename", in.From, map[string]any{"to": in.To})
	writeJSON(w, http.StatusOK, map[string]string{"dataset": in.To})
}

func (s *Server) storageDatasetDestroy(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	recursive, _ := strconv.ParseBool(strings.TrimSpace(q.Get("recursive")))
	name := strings.TrimSpace(q.Get("dataset"))
	if err := svc.DestroyDataset(r.Context(), name, q.Get("typed"), recursive); err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.dataset.destroy", name, map[string]any{"recursive": recursive})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) storageSnapshots(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	items, err := svc.Snapshots(r.Context(), r.URL.Query().Get("dataset"))
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	if items == nil {
		items = []storage.Snapshot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) storageSnapshotCreate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		Dataset string `json:"dataset"`
		Name    string `json:"name"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	snap, err := svc.CreateSnapshot(r.Context(), in.Dataset, in.Name, s.now())
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.snapshot.create", snap.Name, nil)
	writeJSON(w, http.StatusCreated, snap)
}

func (s *Server) storageSnapshotDestroy(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		Dataset string `json:"dataset"`
		Name    string `json:"name"`
		Typed   string `json:"typed"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := svc.DestroySnapshot(r.Context(), in.Dataset, in.Name, in.Typed); err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.snapshot.destroy", in.Dataset+"@"+in.Name, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) storageSnapshotRollback(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		Dataset string `json:"dataset"`
		Name    string `json:"name"`
		Typed   string `json:"typed"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if err := svc.RollbackSnapshot(r.Context(), in.Dataset, in.Name, in.Typed); err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.snapshot.rollback", in.Dataset+"@"+in.Name, nil)
	writeJSON(w, http.StatusOK, map[string]string{"dataset": in.Dataset, "snapshot": in.Name})
}

func (s *Server) storageSnapshotDiff(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	items, err := svc.DiffSnapshot(r.Context(), q.Get("dataset"), q.Get("snapshot"))
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	if items == nil {
		items = []storage.SnapshotChange{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) storageSnapshotRestoreFile(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		Dataset  string `json:"dataset"`
		Snapshot string `json:"snapshot"`
		Path     string `json:"path"`
		Typed    string `json:"typed"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	res, err := svc.RestoreSnapshotFile(r.Context(), in.Dataset, in.Snapshot, in.Path, in.Typed)
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.snapshot.restore", in.Dataset+"@"+in.Snapshot, map[string]any{"path": res.Path})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) storagePolicies(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	items, err := svc.SnapshotPolicies(r.Context())
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	if items == nil {
		items = []storage.Policy{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) storagePolicyPut(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	var in storage.Policy
	if !decodeJSON(w, r, &in) {
		return
	}
	pol, err := svc.SetPolicy(r.Context(), in)
	if err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.policy.set", pol.Dataset, map[string]any{"hourly": pol.Hourly, "daily": pol.Daily, "weekly": pol.Weekly})
	writeJSON(w, http.StatusOK, pol)
}

// storagePoliciesApply runs every policy now instead of waiting for the hourly runner. One job covers all datasets:
// its message names the dataset it is on and its error names the one that failed, while the runner keeps the others.
func (s *Server) storagePoliciesApply(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	if s.opts.Jobs == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "jobs-unavailable", "The job registry is not available", "")
		return
	}
	p, _ := PrincipalFrom(r.Context())
	job, err := s.opts.Jobs.Start(r.Context(), "storage.snapshot.policy", p.Username, nil,
		func(ctx context.Context, report jobs.Reporter) error {
			policies, err := svc.SnapshotPolicies(ctx)
			if err != nil {
				return err
			}
			if len(policies) == 0 {
				report(1, "no policy to apply")
				return nil
			}
			created, pruned := 0, 0
			for i, pol := range policies {
				report(float64(i)/float64(len(policies)), "dataset "+pol.Dataset)
				c, pr, err := svc.ApplyPolicy(ctx, pol, s.now())
				if err != nil {
					return fmt.Errorf("%s: %w", pol.Dataset, err)
				}
				created += c
				pruned += pr
			}
			report(1, fmt.Sprintf("%d snapshots created, %d pruned", created, pruned))
			return nil
		})
	if err != nil {
		s.opts.Log.Error("policy apply failed to start", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
		return
	}
	s.auditAccess(r, "storage.policy.apply", "", map[string]any{"jobId": job.ID})
	writeJSON(w, http.StatusAccepted, map[string]any{"jobId": job.ID, "kind": job.Kind})
}

func (s *Server) storagePolicyDelete(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.storageSvc(w, r)
	if !ok {
		return
	}
	dataset := r.URL.Query().Get("dataset")
	if err := svc.DeletePolicy(r.Context(), dataset); err != nil {
		s.writeStorageError(w, r, err)
		return
	}
	s.auditAccess(r, "storage.policy.delete", dataset, nil)
	w.WriteHeader(http.StatusNoContent)
}
