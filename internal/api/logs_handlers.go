package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/serpis172/Yubeos/internal/journal"
	"github.com/serpis172/Yubeos/internal/priv"
	"github.com/serpis172/Yubeos/internal/problem"
)

// Unit logs (docs/ROADMAP.md Item 12, second half). The lines come from the helper, which runs a fixed
// `journalctl -u <unit> -n <lines> --no-pager`; the unit comes from a closed list and the count is capped. Reading is
// administrator-only and has no side effect.
func (s *Server) registerLogRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/system/logs", s.require(RoleAdmin, s.systemLogs))
}

func (s *Server) systemLogs(w http.ResponseWriter, r *http.Request) {
	if s.opts.Logs == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "logs-unavailable", "Unit logs are not available",
			"the daemon has no privileged log reader")
		return
	}
	unit, lines, err := journal.Normalize(r.URL.Query().Get("unit"), atoiOrZero(r.URL.Query().Get("lines")))
	if err != nil {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid log request", err.Error())
		return
	}
	out, err := s.opts.Logs.Read(r.Context(), unit, lines)
	if err != nil {
		if errors.Is(err, journal.ErrInvalid) {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid log request", err.Error())
			return
		}
		var pe *priv.Error
		if errors.As(err, &pe) && pe.Code == priv.CodeUnavailable {
			problem.Write(w, r, http.StatusServiceUnavailable, "logs-unavailable", "The journal is not readable",
				pe.Message)
			return
		}
		s.opts.Log.Warn("unit log read failed", "reqId", RequestID(r.Context()), "unit", unit, "err", err)
		problem.Write(w, r, http.StatusServiceUnavailable, "logs-unavailable", "The journal is not readable",
			"start yubeos-priv and check that journalctl is installed")
		return
	}
	if out == nil {
		out = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"unit": unit, "lines": out})
}

// atoiOrZero parses an optional integer; an invalid value becomes 0, which Normalize turns into the default count or
// rejects at the cap (never a silently larger read).
func atoiOrZero(v string) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0
	}
	return n
}
