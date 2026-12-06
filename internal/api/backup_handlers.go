package api

import (
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/serpis172/Yubeos/internal/backup"
	"github.com/serpis172/Yubeos/internal/problem"
	"github.com/serpis172/Yubeos/internal/version"
)

// The backup archive is available from the page (here) and from the shell (`yubeosctl backup`); restoring is
// CLI-only because it replaces the database the daemon is using (docs/ROADMAP.md Item 8). The archive carries the
// database and the configuration, never the helper's credential store or file data.
func (s *Server) registerBackupRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/system/export", s.require(RoleAdmin, s.systemExport))
}

func (s *Server) systemExport(w http.ResponseWriter, r *http.Request) {
	if s.opts.DB == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "backup-unavailable", "The state export is not available",
			"the daemon has no database handle")
		return
	}
	// Build the archive in a temporary file: an error halfway through then becomes a problem document instead of a
	// truncated download that looks complete.
	f, err := os.CreateTemp("", "yubeos-export-*.tar.gz")
	if err != nil {
		s.opts.Log.Error("state export failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
		return
	}
	name := f.Name()
	defer func() { _ = f.Close(); _ = os.Remove(name) }()

	now := s.opts.Clock.Now()
	if err := backup.Export(r.Context(), s.opts.DB, s.opts.ConfigPath, version.Version, now, f); err != nil {
		s.opts.Log.Error("state export failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
		return
	}
	if err := f.Sync(); err != nil {
		problem.Internal(w, r)
		return
	}
	if _, err := f.Seek(0, 0); err != nil {
		problem.Internal(w, r)
		return
	}
	s.auditAccess(r, "system.export", "backup", nil)
	filename := fmt.Sprintf("yubeos-backup-%s.tar.gz", now.UTC().Format("20060102-150405"))
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, filename, now.UTC().Truncate(time.Second), f)
}
