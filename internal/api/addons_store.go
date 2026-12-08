package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/serpis172/Yubeos/internal/addons"
	"github.com/serpis172/Yubeos/internal/problem"
)

// CasaOS-format app store (docs/modules/addons.md §8): the applications CasaOS publishes, converted into Yubeos
// packages, plus the container log of an installed add-on.

type storeAppDTO struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Tagline     addons.Loc         `json:"tagline"`
	Description addons.Loc         `json:"description"`
	Icon        string             `json:"icon,omitempty"`
	Thumbnail   string             `json:"thumbnail,omitempty"`
	Screenshots []string           `json:"screenshots,omitempty"`
	Category    string             `json:"category,omitempty"`
	Version     string             `json:"version,omitempty"`
	Author      string             `json:"author,omitempty"`
	Website     string             `json:"website,omitempty"`
	Repo        string             `json:"repo,omitempty"`
	Index       string             `json:"index,omitempty"`
	Ports       []addons.StorePort `json:"ports,omitempty"`
	Volumes     []string           `json:"volumes,omitempty"`
	Permissions []string           `json:"permissions,omitempty"`
	Installed   bool               `json:"installed"`
	State       string             `json:"state,omitempty"`
}

type storeDTO struct {
	Items  []storeAppDTO       `json:"items"`
	Errors []addons.StoreError `json:"errors,omitempty"`
}

func (s *Server) registerAddonStoreRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/addons/store", s.require(RoleUser, s.addonsStore))
	mux.Handle("GET /api/v1/addons/{id}/logs", s.require(RoleAdmin, s.addonsLogs))
}

// addonBaseDir is the directory add-on packages are written to: the store rewrites /DATA paths against it.
func (s *Server) addonBaseDir() string {
	if s.opts.AddonsMgr != nil && s.opts.AddonsMgr.Dir != "" {
		return s.opts.AddonsMgr.Dir
	}
	return "/var/lib/yubeos/addons"
}

func (s *Server) storeApps() ([]addons.StoreApp, []addons.StoreError) {
	if s.opts.AddonsStore == nil {
		return nil, nil
	}
	return s.opts.AddonsStore.Load(s.addonBaseDir())
}

func (s *Server) addonsStore(w http.ResponseWriter, r *http.Request) {
	if s.opts.AddonsStore == nil || (!s.opts.Config.Addons.Enabled && !s.opts.Demo) {
		writeJSON(w, http.StatusOK, storeDTO{Items: []storeAppDTO{}})
		return
	}
	apps, errs := s.storeApps()
	installed := map[string]addons.Addon{}
	if s.opts.Addons != nil {
		if list, err := s.opts.Addons.List(r.Context()); err == nil {
			for _, a := range list {
				installed[a.ID] = a
			}
		}
	}
	out := storeDTO{Items: make([]storeAppDTO, 0, len(apps)), Errors: errs}
	for _, a := range apps {
		dto := storeAppDTO{
			ID: a.ID, Name: a.DisplayTitle(false), Tagline: a.Tagline, Description: a.Description,
			Icon: a.Icon, Thumbnail: a.Thumbnail, Screenshots: a.Screenshots, Category: storeCategory(a.Category),
			Version: a.Version, Author: storeDeveloper(a), Website: a.Website, Repo: a.Repo, Index: a.Index,
			Ports: a.Ports, Volumes: a.Volumes, Permissions: a.Permissions,
		}
		if in, ok := installed[a.ID]; ok {
			dto.Installed, dto.State = true, in.State
		}
		out.Items = append(out.Items, dto)
	}
	writeJSON(w, http.StatusOK, out)
}

// storeCategory is the CasaOS category as the page shows it ("Networking", "Media"…), not as an id.
func storeCategory(c string) string {
	c = strings.TrimSpace(c)
	if c == "" {
		return ""
	}
	return c
}

func (s *Server) addonsLogs(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validAddonID(id) {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid add-on id", "")
		return
	}
	if s.opts.AddonLogs == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "logs-unavailable", "Container logs are not available", "")
		return
	}
	lines := 200
	if v := r.URL.Query().Get("lines"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid lines", "lines must be 1..500")
			return
		}
		lines = n
	}
	out, err := s.opts.AddonLogs.Logs(r.Context(), id, lines)
	if err != nil {
		if errors.Is(err, addons.ErrNotFound) {
			problem.NotFound(w, r)
			return
		}
		s.opts.Log.Warn("add-on logs failed", "id", id, "err", err)
		problem.Write(w, r, http.StatusBadGateway, "logs-failed", "Could not read the container logs", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "lines": addons.NormalizeLogs(out, lines)})
}

// storeDeveloper is the author Yubeos shows on a store card.
func storeDeveloper(a addons.StoreApp) string {
	for _, v := range []string{a.Developer, a.Author} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
