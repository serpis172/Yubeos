package api

import (
	"errors"
	"net/http"

	"github.com/serpis172/Yubeos/internal/problem"
	"github.com/serpis172/Yubeos/internal/vms"
)

// Virtual Machines routes (docs/modules/vms.md). Reading is available to every signed-in user; creating, controlling
// and deleting a domain is admin-only, and deletion also needs a recent step-up plus the typed name.
func (s *Server) registerVMRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/vms", s.require(RoleUser, s.vmsList))
	mux.Handle("GET /api/v1/vms/host", s.require(RoleUser, s.vmsHost))
	mux.Handle("POST /api/v1/vms", s.require(RoleAdmin, s.vmsCreate))
	mux.Handle("POST /api/v1/vms/{name}/action", s.require(RoleAdmin, s.vmsAction))
	mux.Handle("DELETE /api/v1/vms/{name}", s.require(RoleAdmin, s.vmsDelete, stepUp()))
	mux.Handle("POST /api/v1/vms/{name}/console", s.require(RoleAdmin, s.vmConsoleOpen, stepUp()))
	mux.Handle("GET /ws/vms/console/{id}", s.require(RoleAdmin, s.vmConsoleWS))
}

func (s *Server) vmsSvc(w http.ResponseWriter, r *http.Request) (*vms.Service, bool) {
	if s.opts.VMs == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "vms-unavailable", "Virtual machines are not available", "")
		return nil, false
	}
	return s.opts.VMs, true
}

func (s *Server) writeVMError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, vms.ErrNotFound):
		problem.NotFound(w, r)
	case errors.Is(err, vms.ErrExists):
		problem.Write(w, r, http.StatusConflict, "vm-exists", "A virtual machine with this name already exists", err.Error())
	case errors.Is(err, vms.ErrInvalid):
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Request rejected", err.Error())
	case errors.Is(err, vms.ErrUnavailable), errors.Is(err, vms.ErrNotSupported):
		problem.Write(w, r, http.StatusServiceUnavailable, "vms-unavailable", "The virtualization host is not available", err.Error())
	default:
		s.opts.Log.Error("virtual machine operation failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Write(w, r, http.StatusInternalServerError, "vm-failed", "Virtual machine operation failed", err.Error())
	}
}

func (s *Server) vmsList(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.vmsSvc(w, r)
	if !ok {
		return
	}
	items, err := svc.List(r.Context())
	if err != nil {
		s.writeVMError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) vmsHost(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.vmsSvc(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, svc.Host(r.Context()))
}

func (s *Server) vmsCreate(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.vmsSvc(w, r)
	if !ok {
		return
	}
	var spec vms.CreateSpec
	if !decodeJSON(w, r, &spec) {
		return
	}
	vm, err := svc.Create(r.Context(), spec)
	if err != nil {
		s.writeVMError(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	s.opts.Log.Info("virtual machine created", "user", p.Username, "vm", vm.Name, "vcpus", vm.VCPUs,
		"memoryMiB", vm.MemoryMiB, "diskGiB", vm.DiskGiB, "reqId", RequestID(r.Context()))
	writeJSON(w, http.StatusCreated, vm)
}

func (s *Server) vmsAction(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.vmsSvc(w, r)
	if !ok {
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	if err := svc.Action(r.Context(), name, req.Action); err != nil {
		s.writeVMError(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	s.opts.Log.Info("virtual machine action", "user", p.Username, "vm", name, "action", req.Action, "reqId", RequestID(r.Context()))
	writeJSON(w, http.StatusAccepted, map[string]string{"name": name, "action": req.Action})
}

func (s *Server) vmsDelete(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.vmsSvc(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if err := svc.Delete(r.Context(), name, r.URL.Query().Get("name")); err != nil {
		s.writeVMError(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	s.opts.Log.Warn("virtual machine deleted", "user", p.Username, "vm", name, "reqId", RequestID(r.Context()))
	w.WriteHeader(http.StatusNoContent)
}
