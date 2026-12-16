package api

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/addons"
	"github.com/serpis172/Yubeos/internal/events"
	"github.com/serpis172/Yubeos/internal/problem"
)

// CasaOS-format app store (docs/modules/addons.md §8): the applications CasaOS publishes, converted into Yubeos
// packages, plus the container log of an installed add-on.

type storeAppDTO struct {
	ID              string             `json:"id"`
	Name            string             `json:"name"`
	Tagline         addons.Loc         `json:"tagline"`
	Description     addons.Loc         `json:"description"`
	Icon            string             `json:"icon,omitempty"`
	Thumbnail       string             `json:"thumbnail,omitempty"`
	Screenshots     []string           `json:"screenshots,omitempty"`
	Category        string             `json:"category,omitempty"`
	Version         string             `json:"version,omitempty"`
	Author          string             `json:"author,omitempty"`
	Website         string             `json:"website,omitempty"`
	Repo            string             `json:"repo,omitempty"`
	Index           string             `json:"index,omitempty"`
	Ports           []addons.StorePort `json:"ports,omitempty"`
	Volumes         []string           `json:"volumes,omitempty"`
	Permissions     []string           `json:"permissions,omitempty"`
	Installed       bool               `json:"installed"`
	State           string             `json:"state,omitempty"`
	UpdateAvailable bool               `json:"updateAvailable,omitempty"`
}

type storeDTO struct {
	Items  []storeAppDTO       `json:"items"`
	Errors []addons.StoreError `json:"errors,omitempty"`
}

func (s *Server) registerAddonStoreRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/addons/store", s.require(RoleUser, s.addonsStore))
	mux.Handle("GET /api/v1/addons/store/icon/{id}", s.require(RoleUser, s.addonStoreIcon))
	mux.Handle("POST /api/v1/addons/import", s.require(RoleAdmin, s.addonsImport, stepUp()))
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
		// A package whose start failed is still installed: the card must not offer a fresh install over it.
		list, _ := s.opts.Addons.List(r.Context())
		for _, a := range s.withPackages(list) {
			installed[a.ID] = a
		}
	}
	out := storeDTO{Items: make([]storeAppDTO, 0, len(apps)), Errors: errs}
	for _, a := range apps {
		dto := storeAppDTO{
			ID: a.ID, Name: a.DisplayTitle(false), Tagline: a.Tagline, Description: a.Description,
			Icon: storeIconURL(a), Thumbnail: a.Thumbnail, Screenshots: a.Screenshots, Category: storeCategory(a.Category),
			Version: a.Version, Author: storeDeveloper(a), Website: a.Website, Repo: a.Repo, Index: a.Index,
			Ports: a.Ports, Volumes: a.Volumes, Permissions: a.Permissions,
		}
		if in, ok := installed[a.ID]; ok {
			dto.Installed, dto.State = true, in.State
			dto.UpdateAvailable = storeUpdateAvailable(a.Version, in.Version)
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

// storeIconURL points the browser at Yubeos instead of the public CDN the CasaOS store names, so the grid renders on a
// NAS without internet access (the first view caches the file) and opening /addons no longer contacts jsdelivr for
// every card.
func storeIconURL(a addons.StoreApp) string {
	if strings.TrimSpace(a.Icon) == "" {
		return ""
	}
	return "/api/v1/addons/store/icon/" + a.ID
}

// storeUpdateAvailable compares the installed version with the one the store now publishes. Both are free-form in the
// CasaOS catalogue, so this is an inequality on the normalised string, not a semver comparison.
func storeUpdateAvailable(storeVersion, installed string) bool {
	norm := func(v string) string { return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(v), "v"), "V") }
	s, i := norm(storeVersion), norm(installed)
	return s != "" && i != "" && s != i
}

// --- icons served from the NAS ------------------------------------------------------------------------------------

var storeIconClient = &http.Client{Timeout: 15 * time.Second}

// maxIconBytes bounds one cached icon; an SVG or PNG icon is a few KiB.
const maxIconBytes = 512 << 10

func (s *Server) addonStoreIcon(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validAddonID(id) || s.opts.AddonsStore == nil {
		problem.NotFound(w, r)
		return
	}
	app, ok := s.opts.AddonsStore.Get(s.addonBaseDir(), id)
	if !ok {
		problem.NotFound(w, r)
		return
	}
	src, err := url.Parse(strings.TrimSpace(app.Icon))
	if err != nil || src.Scheme != "https" || src.Host == "" {
		problem.NotFound(w, r)
		return
	}
	ext := strings.ToLower(path.Ext(src.Path))
	if len(ext) > 6 {
		ext = ""
	}
	cachePath := ""
	if s.opts.StateDir != "" {
		cachePath = filepath.Join(s.opts.StateDir, "store-icons", id+ext)
		if data, err := os.ReadFile(cachePath); err == nil {
			writeIcon(w, data, ext)
			return
		}
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, src.String(), nil)
	if err != nil {
		problem.NotFound(w, r)
		return
	}
	req.Header.Set("User-Agent", "Yubeos add-on store")
	res, err := storeIconClient.Do(req)
	if err != nil {
		problem.Write(w, r, http.StatusBadGateway, "icon-failed", "Could not fetch the icon", err.Error())
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		problem.Write(w, r, http.StatusBadGateway, "icon-failed", "Could not fetch the icon", res.Status)
		return
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxIconBytes+1))
	if err != nil || len(data) > maxIconBytes {
		problem.Write(w, r, http.StatusBadGateway, "icon-failed", "Could not fetch the icon", "the icon is missing or too large")
		return
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "image/") && http.DetectContentType(data) == "application/octet-stream" {
		problem.Write(w, r, http.StatusBadGateway, "icon-failed", "Could not fetch the icon", "the response is not an image")
		return
	}
	if cachePath != "" {
		if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err == nil {
			tmp := cachePath + ".tmp"
			if os.WriteFile(tmp, data, 0o600) == nil {
				_ = os.Rename(tmp, cachePath)
			}
		}
	}
	writeIcon(w, data, ext)
}

// writeIcon serves an icon without ever letting it run as a document: a remote SVG opened directly must not become a
// script on Yubeos' origin.
func writeIcon(w http.ResponseWriter, data []byte, ext string) {
	ct := mimeForExt(ext)
	if ct == "" {
		ct = http.DetectContentType(data)
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func mimeForExt(ext string) string {
	switch ext {
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	}
	return ""
}

// --- custom compose applications ---------------------------------------------------------------------------------

func (s *Server) addonsImport(w http.ResponseWriter, r *http.Request) {
	if s.opts.AddonsMgr == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "addons-unavailable", "Add-on management is not available", "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 300<<10)
	var req struct {
		ID                string `json:"id"`
		Name              string `json:"name"`
		Compose           string `json:"compose"`
		AcceptPermissions bool   `json:"acceptPermissions"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	app, err := addons.CustomApp(req.ID, req.Name, req.Compose)
	if err != nil {
		s.writeAddonError(w, r, err)
		return
	}
	if err := addons.ValidateApp(app, s.addonBaseDir()); err != nil {
		s.writeAddonError(w, r, err)
		return
	}
	if s.opts.Addons != nil {
		// Both a container and a package on disk count: re-importing over a failed start would overwrite the package
		// the admin is about to inspect.
		list, _ := s.opts.Addons.List(r.Context())
		for _, a := range s.withPackages(list) {
			if a.ID == app.ID {
				problem.Write(w, r, http.StatusConflict, "conflict", "Add-on already installed",
					"remove or update "+app.ID+" instead of importing it again")
				return
			}
		}
	}
	p, _ := PrincipalFrom(r.Context())
	start := time.Now()
	m, err := s.opts.AddonsMgr.InstallStore(r.Context(), app, nil, req.AcceptPermissions)
	if err != nil {
		s.writeAddonError(w, r, err)
		return
	}
	s.opts.Log.Info("custom add-on imported", "user", p.Username, "id", app.ID, "ms", time.Since(start).Milliseconds(),
		"reqId", RequestID(r.Context()))
	s.publishEvent(events.TopicAddon, map[string]any{"id": app.ID, "action": "import"})
	writeJSON(w, http.StatusAccepted, m)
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
