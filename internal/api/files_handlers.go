package api

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/serpis172/Yubeos/internal/files"
	"github.com/serpis172/Yubeos/internal/problem"
)

// File Explorer routes (docs/modules/files.md, Phase 4). A path is always relative to a configured root, the roots are
// filtered per caller (ROADMAP Item 7 stage 1) and every operation runs as the daemon's own account.
func (s *Server) registerFileRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/files/roots", s.require(RoleUser, s.filesRoots, scopeFiles()))
	mux.Handle("GET /api/v1/files/list", s.require(RoleUser, s.filesList, scopeFiles()))
	mux.Handle("GET /api/v1/files/stat", s.require(RoleUser, s.filesStat, scopeFiles()))
	mux.Handle("GET /api/v1/files/download", s.require(RoleUser, s.filesDownload, scopeFiles()))
	mux.Handle("GET /api/v1/files/content", s.require(RoleUser, s.filesContent, scopeFiles()))
	mux.Handle("PUT /api/v1/files/content", s.require(RoleUser, s.filesSave, scopeFiles()))
	mux.Handle("POST /api/v1/files/archive", s.require(RoleUser, s.filesArchive, scopeFiles()))
	mux.Handle("POST /api/v1/files/extract", s.require(RoleUser, s.filesExtract, scopeFiles()))
	mux.Handle("PUT /api/v1/files/upload", s.require(RoleUser, s.filesUpload, scopeFiles()))
	mux.Handle("POST /api/v1/files/mkdir", s.require(RoleUser, s.filesMkdir, scopeFiles()))
	mux.Handle("POST /api/v1/files/rename", s.require(RoleUser, s.filesRename, scopeFiles()))
	mux.Handle("DELETE /api/v1/files", s.require(RoleUser, s.filesDelete, scopeFiles()))
}

func (s *Server) filesSvc(w http.ResponseWriter, r *http.Request) (*files.Service, bool) {
	if !s.opts.Files.Configured() {
		problem.Write(w, r, http.StatusServiceUnavailable, "files-unavailable", "File Explorer is not configured",
			"set files.roots in the configuration")
		return nil, false
	}
	return s.opts.Files, true
}

// filesAccess is the caller whose visible roots are served: an API token acts as its creator, and no route ever widens
// that with a role bypass except the administrator role, which owns the machine and therefore sees every root.
func filesAccess(r *http.Request) files.Access {
	p, _ := PrincipalFrom(r.Context())
	return files.Access{User: p.Username, Admin: p.Role == RoleAdmin, LinuxUser: p.LinuxUser}
}

func (s *Server) writeFilesError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, files.ErrRootNotFound), errors.Is(err, files.ErrNotFound):
		problem.NotFound(w, r)
	case errors.Is(err, files.ErrExists):
		problem.Write(w, r, http.StatusConflict, "conflict", "Already exists", "choose another name or ask to overwrite")
	case errors.Is(err, files.ErrStale):
		problem.Write(w, r, http.StatusConflict, "stale", "The file changed since you opened it",
			"reload it and apply your change again")
	case errors.Is(err, files.ErrArchive):
		problem.Write(w, r, http.StatusUnprocessableEntity, "invalid-archive", "This is not a readable ZIP archive", err.Error())
	case errors.Is(err, files.ErrInvalidPath), errors.Is(err, files.ErrTooLarge):
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid path or name", err.Error())
	case errors.Is(err, files.ErrAccessDenied):
		problem.Write(w, r, http.StatusForbidden, "access-denied", "No write access to this folder",
			"an administrator has not given this account write access here (Settings → Access)")
	case errors.Is(err, files.ErrReadOnly):
		problem.Write(w, r, http.StatusForbidden, "root-read-only", "This root is read-only",
			"the root is configured with mode: ro; an administrator can change it in files.roots")
	case errors.Is(err, files.ErrIsDir):
		problem.Write(w, r, http.StatusBadRequest, "is-a-directory", "That is a folder", "download folders as a ZIP archive")
	case errors.Is(err, files.ErrNotDir):
		problem.Write(w, r, http.StatusBadRequest, "not-a-directory", "Not a folder", "")
	case errors.Is(err, os.ErrPermission):
		problem.Forbidden(w, r, "the server account may not access this path")
	case errors.Is(err, syscall.EROFS):
		// Either a read-only mount or, on a packaged install, a root missing from the unit's ReadWritePaths=
		// (ProtectSystem=strict). Say so: a bare "internal error" sends the admin nowhere.
		problem.Write(w, r, http.StatusConflict, "read-only", "Read-only location",
			"the Yubeos service cannot write here: the folder is on a read-only mount or is not writable for the service; an administrator can check it with `sudo yubeosctl doctor` and fix it with `sudo yubeosctl dropin --reload`")
	default:
		s.opts.Log.Error("files operation failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
	}
}

func (s *Server) filesRoots(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"roots": svc.Roots(filesAccess(r))})
}

func (s *Server) filesList(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	res, err := svc.List(r.Context(), filesAccess(r), q.Get("root"), q.Get("path"), limit, q.Get("after"), q.Get("sort"))
	if err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) filesStat(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	e, err := svc.Stat(r.Context(), filesAccess(r), r.URL.Query().Get("root"), r.URL.Query().Get("path"))
	if err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) filesDownload(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	f, info, err := svc.OpenFile(r.Context(), filesAccess(r), q.Get("root"), q.Get("path"))
	if err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Disposition", contentDisposition("attachment", info.Name()))
	w.Header().Set("Content-Type", "application/octet-stream") // never render uploaded HTML from this origin
	w.Header().Set("ETag", etagOf(info.Size(), info.ModTime().UnixMilli()))
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (s *Server) filesArchive(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	var req struct {
		Root  string   `json:"root"`
		Paths []string `json:"paths"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Paths) == 0 || len(req.Paths) > 5000 {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Nothing to archive", "select 1..5000 paths")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", "yubeos-archive.zip"))
	w.WriteHeader(http.StatusOK)
	if err := svc.Archive(r.Context(), filesAccess(r), req.Root, req.Paths, w); err != nil {
		s.opts.Log.Warn("archive stream ended early", "reqId", RequestID(r.Context()), "err", err)
	}
}

// filesExtract unpacks a .zip already inside the root into a folder next to it (or a chosen one). The archive is
// never trusted: member names are cleaned and the write budget is bounded.
func (s *Server) filesExtract(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	var req struct {
		Root      string `json:"root"`
		Path      string `json:"path"`
		Dest      string `json:"dest"`
		Overwrite bool   `json:"overwrite"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Dest == "" {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Missing destination", "dest is required")
		return
	}
	e, err := svc.ExtractZip(r.Context(), filesAccess(r), req.Root, req.Path, req.Dest, req.Overwrite)
	if err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	s.opts.Log.Info("archive extracted", "reqId", RequestID(r.Context()), "root", req.Root, "path", req.Path, "dest", req.Dest)
	writeJSON(w, http.StatusCreated, e)
}

func (s *Server) filesUpload(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Get("name") == "" {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Missing name", "name is required")
		return
	}
	e, err := svc.Upload(r.Context(), filesAccess(r), q.Get("root"), q.Get("path"), q.Get("name"), io.LimitReader(r.Body, maxUploadBytes+1), q.Get("overwrite") == "1")
	if err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

// maxUploadBytes bounds one request; resumable/chunked uploads arrive in a later phase (docs/modules/files.md §4).
const maxUploadBytes = 32 << 30

func (s *Server) filesMkdir(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	var req struct {
		Root string `json:"root"`
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	e, err := svc.Mkdir(r.Context(), filesAccess(r), req.Root, req.Path, req.Name)
	if err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

func (s *Server) filesRename(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	var req struct {
		Root string `json:"root"`
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	e, err := svc.Rename(r.Context(), filesAccess(r), req.Root, req.Path, req.Name)
	if err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) filesDelete(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	if err := svc.Delete(r.Context(), filesAccess(r), q.Get("root"), q.Get("path"), q.Get("recursive") == "1"); err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// filesContent returns one file for the viewer: text when it is text, and the metadata the UI needs otherwise.
func (s *Server) filesContent(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	tf, err := svc.ReadText(r.Context(), filesAccess(r), q.Get("root"), q.Get("path"))
	if err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, tf)
}

// filesSave writes the editor's content back with the ETag it was opened with, so a second tab cannot silently
// overwrite the first one's change.
func (s *Server) filesSave(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.filesSvc(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, files.MaxEditBytes+64<<10)
	var req struct {
		Root    string `json:"root"`
		Path    string `json:"path"`
		Content string `json:"content"`
		ETag    string `json:"etag"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	tf, err := svc.WriteText(r.Context(), filesAccess(r), req.Root, req.Path, req.Content, req.ETag)
	if err != nil {
		s.writeFilesError(w, r, err)
		return
	}
	s.opts.Log.Info("file saved", "reqId", RequestID(r.Context()), "root", req.Root, "path", req.Path, "bytes", len(req.Content))
	writeJSON(w, http.StatusOK, tf)
}

// contentDisposition builds an RFC 6266 header: ASCII fallback plus filename* for everything else.
func contentDisposition(kind, name string) string {
	fallback := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
	if fallback == "" {
		fallback = "download"
	}
	return kind + `; filename="` + fallback + `"; filename*=UTF-8''` + url.PathEscape(name)
}

func etagOf(size, mtime int64) string {
	return `"` + strconv.FormatInt(size, 10) + "-" + strconv.FormatInt(mtime, 10) + `"`
}
