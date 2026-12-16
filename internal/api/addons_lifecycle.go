package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/addons"
	"github.com/serpis172/Yubeos/internal/events"
	"github.com/serpis172/Yubeos/internal/problem"
)

// Add-on catalogue and lifecycle (docs/modules/addons.md, Phase 7). Installs and removals are admin-only and need a
// step-up; the actual Docker work happens in the privileged helper.
func (s *Server) registerAddonLifecycleRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/addons/catalog", s.require(RoleUser, s.addonsCatalog))
	mux.Handle("GET /api/v1/addons/{id}/manifest", s.require(RoleUser, s.addonsManifest))
	mux.Handle("POST /api/v1/addons/{id}/action", s.require(RoleAdmin, s.addonsAction, stepUp()))
	mux.Handle("DELETE /api/v1/addons/{id}", s.require(RoleAdmin, s.addonsRemove, stepUp()))
}

type catalogEntryDTO struct {
	addons.CatalogEntry
	Installed bool   `json:"installed"`
	State     string `json:"state,omitempty"`
}

type catalogDTO struct {
	Items  []catalogEntryDTO `json:"items"`
	Errors []string          `json:"errors,omitempty"`
}

func (s *Server) catalogue(ctx context.Context) (addons.Index, []string) {
	if s.opts.Demo || s.opts.AddonsCatalog == nil {
		return addons.DemoIndex(), nil
	}
	var (
		merged addons.Index
		errs   []string
	)
	for _, c := range s.opts.Config.Addons.Catalogs {
		idx, _, err := s.opts.AddonsCatalog.Refresh(ctx, c.ID, c.URL)
		if err != nil {
			errs = append(errs, c.ID+": "+err.Error())
			continue
		}
		merged.Addons = append(merged.Addons, idx.Addons...)
	}
	return merged, errs
}

func (s *Server) addonsCatalog(w http.ResponseWriter, r *http.Request) {
	idx, errs := s.catalogue(r.Context())
	out := catalogDTO{Items: []catalogEntryDTO{}, Errors: errs}
	installed := map[string]addons.Addon{}
	if s.opts.Addons != nil {
		if list, err := s.opts.Addons.List(r.Context()); err == nil {
			for _, a := range list {
				installed[a.ID] = a
			}
		}
	}
	for _, e := range idx.Addons {
		dto := catalogEntryDTO{CatalogEntry: e}
		if a, ok := installed[e.ID]; ok {
			dto.Installed = true
			dto.State = a.State
		}
		out.Items = append(out.Items, dto)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) addonsManifest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validAddonID(id) {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid add-on id", "")
		return
	}
	if s.opts.Demo {
		writeJSON(w, http.StatusOK, addons.DemoManifest(id))
		return
	}
	idx, _ := s.catalogue(r.Context())
	for _, e := range idx.Addons {
		if e.ID == id {
			if s.opts.AddonsCatalog == nil {
				problem.Write(w, r, http.StatusServiceUnavailable, "catalog-unavailable", "Catalogue unavailable", "")
				return
			}
			m, err := s.opts.AddonsCatalog.FetchManifest(r.Context(), e.Manifest)
			if err != nil {
				problem.Write(w, r, http.StatusBadGateway, "manifest-failed", "Could not read the manifest", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, m)
			return
		}
	}
	problem.NotFound(w, r)
}

func validAddonID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

func (s *Server) addonsAction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validAddonID(id) {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid add-on id", "")
		return
	}
	if s.opts.AddonsMgr == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "addons-unavailable", "Add-on management is not available", "")
		return
	}
	var req struct {
		Action            string            `json:"action"`
		Values            map[string]string `json:"values"`
		AcceptPermissions bool              `json:"acceptPermissions"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	action := strings.TrimSpace(req.Action)
	p, _ := PrincipalFrom(r.Context())
	start := time.Now()
	switch action {
	case addons.ActionInstall:
		idx, _ := s.catalogue(r.Context())
		var entry *addons.CatalogEntry
		for i := range idx.Addons {
			if idx.Addons[i].ID == id {
				entry = &idx.Addons[i]
			}
		}
		if entry == nil {
			// Not in a Yubeos catalogue: try the CasaOS-format store, which is where most apps come from.
			if s.opts.AddonsStore != nil {
				if app, ok := s.opts.AddonsStore.Get(s.addonBaseDir(), id); ok {
					m, err := s.opts.AddonsMgr.InstallStore(r.Context(), app, req.Values, req.AcceptPermissions)
					if err != nil {
						s.writeAddonError(w, r, err)
						return
					}
					s.opts.Log.Info("store add-on installed", "user", p.Username, "id", id, "version", m.Metadata.Version,
						"ms", time.Since(start).Milliseconds(), "reqId", RequestID(r.Context()))
					s.publishEvent(events.TopicAddon, map[string]any{"id": id, "action": action})
					writeJSON(w, http.StatusAccepted, m)
					return
				}
			}
			problem.NotFound(w, r)
			return
		}
		m, err := s.opts.AddonsMgr.Install(r.Context(), *entry, req.Values, req.AcceptPermissions)
		if err != nil {
			s.writeAddonError(w, r, err)
			return
		}
		s.opts.Log.Info("add-on installed", "user", p.Username, "id", id, "version", m.Metadata.Version,
			"ms", time.Since(start).Milliseconds(), "reqId", RequestID(r.Context()))
		s.publishEvent(events.TopicAddon, map[string]any{"id": id, "action": action})
		writeJSON(w, http.StatusAccepted, m)
	case addons.ActionStart, addons.ActionStop, addons.ActionRestart, addons.ActionUpdate, addons.ActionRollback:
		if err := s.opts.AddonsMgr.Action(r.Context(), id, action); err != nil {
			s.writeAddonError(w, r, err)
			return
		}
		s.publishEvent(events.TopicAddon, map[string]any{"id": id, "action": action})
		writeJSON(w, http.StatusAccepted, map[string]string{"action": action, "id": id})
	default:
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Unknown action",
			"action must be install|start|stop|restart|update|rollback")
	}
}

func (s *Server) addonsRemove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.opts.AddonsMgr == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "addons-unavailable", "Add-on management is not available", "")
		return
	}
	deleteData := r.URL.Query().Get("deleteData") == "1"
	if err := s.opts.AddonsMgr.Remove(r.Context(), id, deleteData); err != nil {
		s.writeAddonError(w, r, err)
		return
	}
	p, _ := PrincipalFrom(r.Context())
	s.opts.Log.Warn("add-on removed", "user", p.Username, "id", id, "deleteData", deleteData, "reqId", RequestID(r.Context()))
	s.publishEvent(events.TopicAddon, map[string]any{"id": id, "action": "remove"})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) writeAddonError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, addons.ErrInvalidManifest) {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid add-on", err.Error())
		return
	}
	s.opts.Log.Error("add-on operation failed", "reqId", RequestID(r.Context()), "err", err)
	problem.Write(w, r, http.StatusBadGateway, "addon-failed", "Add-on operation failed", err.Error())
}
