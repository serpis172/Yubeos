package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/serpis172/Yubeos/internal/events"
	"github.com/serpis172/Yubeos/internal/health"
	"github.com/serpis172/Yubeos/internal/problem"
)

// Health alerts (docs/ROADMAP.md Item 5). Reading the inbox is open to every signed-in user (the dashboard already
// shows pool and disk health); acknowledging and silencing are administrator actions and are audited. The webhook URL
// never leaves the daemon: GET returns whether it is configured and its host only.
func (s *Server) registerAlertRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/alerts", s.require(RoleUser, s.alertsList))
	mux.Handle("POST /api/v1/alerts/check", s.require(RoleAdmin, s.alertsCheck))
	mux.Handle("POST /api/v1/alerts/{id}/ack", s.require(RoleAdmin, s.alertAck))
	mux.Handle("POST /api/v1/alerts/{id}/silence", s.require(RoleAdmin, s.alertSilence))
	mux.Handle("GET /api/v1/settings/notifications", s.require(RoleAdmin, s.notificationsGet))
	mux.Handle("PUT /api/v1/settings/notifications", s.require(RoleAdmin, s.notificationsPut, stepUp()))
	mux.Handle("GET /api/v1/settings/smtp", s.require(RoleAdmin, s.smtpGet))
	mux.Handle("PUT /api/v1/settings/smtp", s.require(RoleAdmin, s.smtpPut, stepUp()))
	mux.Handle("GET /api/v1/settings/alerts/rules", s.require(RoleAdmin, s.alertRulesGet))
	mux.Handle("PUT /api/v1/settings/alerts/rules/{rule}", s.require(RoleAdmin, s.alertRulesPut, stepUp()))
}

type alertSummary struct {
	Open         int `json:"open"`
	Acknowledged int `json:"acknowledged"`
	Critical     int `json:"critical"`
	Warning      int `json:"warning"`
}

type alertList struct {
	Items   []health.Alert `json:"items"`
	Summary alertSummary   `json:"summary"`
}

func summarise(rows []health.Alert) alertSummary {
	var sum alertSummary
	for _, a := range rows {
		switch a.State {
		case health.StateOpen:
			sum.Open++
		case health.StateAcknowledged:
			sum.Acknowledged++
		}
		if a.Severity == health.Critical {
			sum.Critical++
		} else {
			sum.Warning++
		}
	}
	return sum
}

func (s *Server) alertsSvc(w http.ResponseWriter, r *http.Request) (*health.Service, bool) {
	if s.opts.Alerts == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "alerts-unavailable", "Alerts are not available",
			"the daemon has no alert store")
		return nil, false
	}
	return s.opts.Alerts, true
}

func (s *Server) writeAlertError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, health.ErrNotFound):
		problem.NotFound(w, r)
	case errors.Is(err, health.ErrState):
		problem.Write(w, r, http.StatusConflict, "alert-state", "The alert is not open", err.Error())
	case errors.Is(err, health.ErrInvalid):
		problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid alert request", err.Error())
	default:
		s.opts.Log.Error("alert operation failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Internal(w, r)
	}
}

func (s *Server) alertsList(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	includeResolved := strings.EqualFold(strings.TrimSpace(q.Get("state")), "all")
	limit := 0
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			problem.Write(w, r, http.StatusUnprocessableEntity, "validation", "Invalid alert filter", "limit must be a positive integer")
			return
		}
		limit = n
	}
	// The summary always describes the live inbox, even when the page asks for the history.
	active, err := svc.List(r.Context(), false, health.MaxList)
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	items := active
	if includeResolved {
		if items, err = svc.List(r.Context(), true, limit); err != nil {
			s.writeAlertError(w, r, err)
			return
		}
	} else if limit > 0 && limit < len(active) {
		items = active[:limit]
	}
	if items == nil {
		items = []health.Alert{}
	}
	writeJSON(w, http.StatusOK, alertList{Items: items, Summary: summarise(active)})
}

// alertsCheck runs one evaluation now instead of waiting for the five-minute poll. It is the "check now" button and the
// fastest way to confirm a rule after changing a pool or a disk.
func (s *Server) alertsCheck(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	if s.opts.AlertsCollect == nil {
		problem.Write(w, r, http.StatusServiceUnavailable, "alerts-unavailable", "Alerts cannot be evaluated here",
			"the daemon has no collector wired")
		return
	}
	obs, err := s.opts.AlertsCollect(r.Context())
	if err != nil && len(obs) == 0 {
		s.opts.Log.Error("alert collection failed", "reqId", RequestID(r.Context()), "err", err)
		problem.Write(w, r, http.StatusServiceUnavailable, "collect-failed", "Could not read the disks",
			"the storage backend did not answer; nothing was changed")
		return
	}
	res, err := svc.Sync(r.Context(), obs)
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	s.auditAccess(r, "alerts.check", "", map[string]any{"opened": res.Opened, "resolved": res.Resolved, "notified": res.Notified})
	if res.Opened > 0 || res.Resolved > 0 {
		s.publishEvent(events.TopicAlert, res)
	}
	writeJSON(w, http.StatusOK, res)
}

func alertID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		problem.NotFound(w, r)
		return 0, false
	}
	return id, true
}

func (s *Server) alertAck(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	id, ok := alertID(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	a, err := svc.Acknowledge(r.Context(), id, p.Username)
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	s.auditAccess(r, "alerts.ack", a.Rule+":"+a.Subject, map[string]any{"alertId": a.ID, "severity": string(a.Severity)})
	s.publishEvent(events.TopicAlert, a)
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) alertSilence(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	id, ok := alertID(w, r)
	if !ok {
		return
	}
	var in struct {
		Hours int `json:"hours"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	a, err := svc.Silence(r.Context(), id, in.Hours)
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	s.auditAccess(r, "alerts.silence", a.Rule+":"+a.Subject, map[string]any{"alertId": a.ID, "hours": in.Hours})
	s.publishEvent(events.TopicAlert, a)
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) notificationsGet(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	cfg, err := svc.Notifications(r.Context())
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg.Public())
}

func (s *Server) notificationsPut(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		// Omitted fields keep their current value; an empty webhookUrl disables delivery.
		WebhookURL  *string `json:"webhookUrl"`
		MinSeverity *string `json:"minSeverity"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	cfg, err := svc.Notifications(r.Context())
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	if in.WebhookURL != nil {
		cfg.WebhookURL = *in.WebhookURL
	}
	if in.MinSeverity != nil {
		cfg.MinSeverity = health.Severity(*in.MinSeverity)
	}
	saved, err := svc.SetNotifications(r.Context(), cfg)
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	// The URL itself is a secret: the audit trail records that the channel changed, never where it points.
	s.auditAccess(r, "settings.notifications", "", map[string]any{"configured": saved.WebhookURL != "", "minSeverity": string(saved.MinSeverity)})
	writeJSON(w, http.StatusOK, saved.Public())
}

// alertRulesGet lists every rule with its saved setting and the built-in thresholds (A-09).
func (s *Server) alertRulesGet(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	items, err := svc.RuleInfos(r.Context())
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// alertRulesPut replaces one rule's setting: enabled flag, thresholds (0 = defaults) and the silence deadline.
func (s *Server) alertRulesPut(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	rule := r.PathValue("rule")
	var in struct {
		Enabled       bool    `json:"enabled"`
		WarnThreshold float64 `json:"warnThreshold"`
		CritThreshold float64 `json:"critThreshold"`
		SilencedUntil int64   `json:"silencedUntil"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	saved, err := svc.SetRule(r.Context(), health.RuleSetting{
		Rule: rule, Enabled: in.Enabled, WarnThreshold: in.WarnThreshold, CritThreshold: in.CritThreshold,
		SilencedUntil: in.SilencedUntil,
	})
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	s.auditAccess(r, "settings.alert-rule", rule, map[string]any{"enabled": saved.Enabled,
		"warnThreshold": saved.WarnThreshold, "critThreshold": saved.CritThreshold, "silenced": saved.SilencedUntil > 0})
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) smtpGet(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	cfg, err := svc.SMTPNotificationSettings(r.Context())
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg.Public())
}

// smtpPut replaces the mail channel. "host": "" disables delivery; an empty password keeps the stored one, so the page
// never has to display or round-trip a secret to change a recipient.
func (s *Server) smtpPut(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.alertsSvc(w, r)
	if !ok {
		return
	}
	var in struct {
		Host        string   `json:"host"`
		Port        int      `json:"port"`
		From        string   `json:"from"`
		To          []string `json:"to"`
		Username    string   `json:"username"`
		Password    string   `json:"password"`
		Security    string   `json:"security"`
		MinSeverity string   `json:"minSeverity"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	saved, err := svc.SetSMTPNotificationSettings(r.Context(), health.SMTPSettings{
		Host: in.Host, Port: in.Port, From: in.From, To: in.To, Username: in.Username, Password: in.Password,
		Security: in.Security, MinSeverity: health.Severity(in.MinSeverity)})
	if err != nil {
		s.writeAlertError(w, r, err)
		return
	}
	// The password is a secret: the audit trail records that the channel changed, never the credentials.
	s.auditAccess(r, "settings.smtp", "", map[string]any{"configured": saved.Enabled(), "host": saved.Host,
		"minSeverity": string(saved.MinSeverity)})
	writeJSON(w, http.StatusOK, saved.Public())
}
