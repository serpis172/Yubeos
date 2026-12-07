package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/serpis172/Yubeos/internal/backup"
	"github.com/serpis172/Yubeos/internal/problem"
)

// maxRestoreUpload bounds one uploaded archive; the backup package enforces the same ceiling.
const maxRestoreUpload = 64 << 20

// POST /system/restore (docs/ROADMAP.md Item 8). The upload is verified completely and queued: yubeosd applies it on
// its next start, before opening SQLite. Replacing the database of a running daemon would race every request, so the
// route does not pretend to be a hot restore; the answer names the restart it needs.
func (s *Server) registerRestoreRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/system/restore", s.require(RoleAdmin, s.systemRestore, stepUp()))
}

func (s *Server) systemRestore(w http.ResponseWriter, r *http.Request) {
	if s.opts.StateDir == "" || s.opts.LatestSchema == 0 {
		problem.Write(w, r, http.StatusServiceUnavailable, "restore-unavailable", "Restore is not available",
			"the daemon does not know its state directory or schema version")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRestoreUpload+(1<<20))
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			problem.Write(w, r, http.StatusRequestEntityTooLarge, "payload-too-large", "The archive is too large", "")
			return
		}
		problem.Write(w, r, http.StatusBadRequest, "invalid-upload", "Expected a multipart upload",
			"send the archive in the `archive` field and type `restore` in the `typed` field")
		return
	}
	if r.FormValue("typed") != "restore" {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Typed confirmation missing",
			`type "restore" in the typed field to confirm`)
		return
	}
	f, _, err := r.FormFile("archive")
	if err != nil {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "The archive is missing", "attach a yubeosctl backup archive")
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxRestoreUpload+1))
	if err != nil {
		problem.Write(w, r, http.StatusBadRequest, "invalid-upload", "Could not read the upload", "")
		return
	}
	if len(data) > maxRestoreUpload {
		problem.Write(w, r, http.StatusRequestEntityTooLarge, "payload-too-large", "The archive is too large", "")
		return
	}
	manifest, err := backup.Stage(data, s.opts.StateDir, s.opts.LatestSchema)
	switch {
	case errors.Is(err, backup.ErrNewerSchema):
		problem.Write(w, r, http.StatusConflict, "archive-newer", "The archive needs a newer Yubeos",
			"install the version that wrote it, or export again from this one")
		return
	case errors.Is(err, backup.ErrInvalidArchive):
		problem.Write(w, r, http.StatusUnprocessableEntity, "invalid-archive", "The archive was refused", err.Error())
		return
	case err != nil:
		s.opts.Log.Error("restore staging failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
		return
	}
	s.auditAccess(r, "system.restore.staged", "", map[string]any{"schemaVersion": manifest.SchemaVersion,
		"appVersion": manifest.AppVersion, "bytes": len(data)})
	writeJSON(w, http.StatusAccepted, map[string]any{
		"queued":        true,
		"schemaVersion": manifest.SchemaVersion,
		"appVersion":    manifest.AppVersion,
		"restart":       "systemctl restart yubeosd",
	})
}
