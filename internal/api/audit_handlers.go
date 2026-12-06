package api

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/audit"
	"github.com/serpis172/Yubeos/internal/problem"
)

// The audit log is hash-chained but was readable only from a shell (`yubeosctl audit verify`). The viewer is
// read-only by design: no route deletes, edits or clears a row (docs/ROADMAP.md Item 12, docs/SECURITY.md §7).
func (s *Server) registerAuditRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/audit", s.require(RoleAdmin, s.auditList))
}

// auditPage is one page of the chain: rows oldest-first plus whether the chain around them still verifies.
type auditPage struct {
	Items      []audit.Row `json:"items"`
	NextCursor string      `json:"nextCursor,omitempty"`
	Chain      auditChain  `json:"chain"`
}

// auditChain reports the result of recomputing the hashes of the returned rows. A failure is shown in the page
// instead of hiding the rows: an incident viewer must see a tampered log, not an empty list.
type auditChain struct {
	OK      bool   `json:"ok"`
	Checked int    `json:"checked"`
	Error   string `json:"error,omitempty"`
}

func (s *Server) auditList(w http.ResponseWriter, r *http.Request) {
	if s.opts.Audit == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "audit-unavailable", "The audit log is not available",
			"the daemon has no audit log")
		return
	}
	q := r.URL.Query()
	filter := audit.Filter{Actor: strings.TrimSpace(q.Get("actor")), Action: strings.TrimSpace(q.Get("action"))}
	if v := strings.TrimSpace(q.Get("from")); v != "" {
		ts, err := parseAuditTime(v)
		if err != nil {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid audit filter", "from must be RFC 3339 or Unix milliseconds")
			return
		}
		filter.From = ts
	}
	if v := strings.TrimSpace(q.Get("to")); v != "" {
		ts, err := parseAuditTime(v)
		if err != nil {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid audit filter", "to must be RFC 3339 or Unix milliseconds")
			return
		}
		filter.To = ts
	}
	if v := strings.TrimSpace(q.Get("cursor")); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id < 0 {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid audit filter", "cursor must be an audit entry id")
			return
		}
		filter.AfterID = id
	}
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid audit filter", "limit must be a positive integer")
			return
		}
		filter.Limit = n
	}

	rows, err := s.opts.Audit.List(r.Context(), filter)
	if err != nil {
		s.opts.Log.Error("audit list failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
		return
	}

	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" || format == "json" {
		page := auditPage{Items: rows, Chain: auditChain{OK: true}}
		if len(rows) > 0 {
			checked, verr := s.opts.Audit.VerifyRange(r.Context(), rows[0].ID, rows[len(rows)-1].ID)
			page.Chain.Checked = checked
			if verr != nil {
				page.Chain.OK = false
				page.Chain.Error = verr.Error()
			}
			if len(rows) == filterLimit(filter) {
				page.NextCursor = strconv.FormatInt(rows[len(rows)-1].ID, 10)
			}
		}
		writeJSON(w, http.StatusOK, page)
		return
	}
	if format != "ndjson" && format != "csv" {
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid audit export format", "format must be json, ndjson or csv")
		return
	}

	s.auditAccess(r, "audit.export", format, map[string]any{"actor": filter.Actor, "action": filter.Action, "from": filter.From, "to": filter.To})
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"yubeos-audit.%s\"", format))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if format == "ndjson" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		enc := json.NewEncoder(w)
		for _, row := range rows {
			if err := enc.Encode(row); err != nil {
				return
			}
		}
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	cw := csv.NewWriter(w)
	defer cw.Flush()
	_ = cw.Write([]string{"id", "ts", "actor", "role", "ip", "reqId", "action", "target", "result", "jobId", "params"})
	for _, row := range rows {
		_ = cw.Write([]string{
			strconv.FormatInt(row.ID, 10), time.UnixMilli(row.TS).UTC().Format(time.RFC3339), row.Actor, row.Role, row.IP,
			row.ReqID, row.Action, row.Target, row.Result, row.JobID, string(row.Params),
		})
	}
}

// filterLimit mirrors the store's default (50) so NextCursor is only set when a further page may exist.
func filterLimit(f audit.Filter) int {
	if f.Limit <= 0 {
		return 50
	}
	if f.Limit > audit.MaxFilterLimit {
		return audit.MaxFilterLimit
	}
	return f.Limit
}

// parseAuditTime accepts RFC 3339 (what the page sends) and Unix milliseconds (what scripts send).
func parseAuditTime(v string) (int64, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UnixMilli(), nil
	}
	ms, err := strconv.ParseInt(v, 10, 64)
	if err != nil || ms < 0 {
		return 0, errors.New("invalid time")
	}
	return ms, nil
}
