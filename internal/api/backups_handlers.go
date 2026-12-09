package api

import (
	"net/http"

	"github.com/serpis172/Yubeos/internal/problem"
)

// Scheduled backups (docs/ROADMAP.md Item 8): the daemon writes the archive on a timer, and an administrator can ask
// for one now. Both paths go through the job registry, so the tray shows the same row either way.
func (s *Server) registerBackupRunRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/backups", s.require(RoleAdmin, s.backupsRun))
}

func (s *Server) backupsRun(w http.ResponseWriter, r *http.Request) {
	if s.opts.Backups == nil || s.opts.Jobs == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "backup-unavailable", "Backups are not available",
			"the daemon was started without a state directory")
		return
	}
	p, _ := PrincipalFrom(r.Context())
	job, err := s.opts.Backups.Start(r.Context(), p.Username)
	if err != nil {
		s.opts.Log.Error("backup not started", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
		return
	}
	s.auditAccess(r, "backup.start", job.ID, map[string]any{"dir": "state"})
	writeJSON(w, http.StatusAccepted, job)
}
