package health

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// MaxSilenceHours bounds how long one alert can be muted, so "silence for a year" is not a way to forget a disk.
const MaxSilenceHours = 168

// Service keeps the inbox in sync with what the collector sees. The poller lives in yubeosd: this package has no
// goroutine of its own except through Runner.
type Service struct {
	Store    Store
	Settings SettingsStore
	// RuleStore holds the per-rule settings (A-09): enabled flag, thresholds and rule-level silence.
	RuleStore RuleSettingsStore
	// SMTP is the mail channel (nil: no mail). It is independent from the webhook: every configured channel whose
	// minimum severity an alert meets receives it.
	SMTP SMTPStore
	// HTTP delivers the webhook (tests inject an httptest client; nil means a 15 s client).
	HTTP *httpClient
	// Backoff between webhook attempts (nil: 1 s and 4 s, i.e. at most three attempts).
	Backoff []time.Duration
	Now     func() time.Time
	Log     *slog.Logger
}

// SyncResult counts what one poll changed.
type SyncResult struct {
	Opened   int `json:"opened"`
	Resolved int `json:"resolved"`
	Notified int `json:"notified"`
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func alertKey(rule, subject string) string { return rule + "\x00" + subject }

// Sync applies every rule to the snapshot, opens (or refreshes) the matching rows, resolves the ones that are gone
// and delivers the new critical/warning ones. A delivery failure never fails the poll: the alert stays in the inbox.
func (s *Service) Sync(ctx context.Context, observations []Observation) (SyncResult, error) {
	var res SyncResult
	if s.Store == nil {
		return res, nil
	}
	now := s.now()
	ruleSettings, err := s.ruleSettings(ctx)
	if err != nil {
		return res, err
	}
	findings := EvaluateWith(observations, ruleSettings)
	active, err := s.Store.OpenAll(ctx)
	if err != nil {
		return res, err
	}
	seen := make(map[string]bool, len(findings))
	for _, f := range findings {
		seen[alertKey(f.Rule, f.Subject)] = true
		a, created, err := s.Store.Raise(ctx, f, now)
		if err != nil {
			return res, err
		}
		if !created {
			continue
		}
		res.Opened++
		if a.SilencedUntil > now.UnixMilli() {
			continue // muted on purpose: keep it in the inbox, do not send it
		}
		if st, ok := ruleSettings[a.Rule]; ok && st.SilencedUntil > now.UnixMilli() {
			continue // rule-level silence (A-09): inbox only until the time passes
		}
		sent, err := s.deliver(ctx, a)
		if err != nil {
			s.logger().Warn("alert delivery failed", "alert", a.ID, "rule", a.Rule, "subject", a.Subject, "err", err)
			continue
		}
		if !sent {
			continue // no channel, or the alert is below its minimum severity
		}
		if err := s.Store.MarkNotified(ctx, a.ID, now); err != nil {
			s.logger().Warn("alert notification stamp failed", "alert", a.ID, "err", err)
		}
		res.Notified++
	}
	for _, a := range active {
		if seen[alertKey(a.Rule, a.Subject)] {
			continue
		}
		if err := s.Resolve(ctx, a.Rule, a.Subject); err != nil {
			return res, err
		}
		res.Resolved++
	}
	return res, nil
}

// Resolve closes the alert for a subject that is healthy again.
func (s *Service) Resolve(ctx context.Context, rule, subject string) error {
	return s.Store.Resolve(ctx, rule, subject, s.now())
}

// List returns the inbox (open and acknowledged) or the history.
func (s *Service) List(ctx context.Context, includeResolved bool, limit int) ([]Alert, error) {
	return s.Store.List(ctx, includeResolved, limit)
}

// Acknowledge records that a human saw the alert; the state becomes "acknowledged" and only the evaluator can
// resolve it.
func (s *Service) Acknowledge(ctx context.Context, id int64, actor string) (Alert, error) {
	if s.Store == nil {
		return Alert{}, ErrNotFound
	}
	return s.Store.Acknowledge(ctx, id, actor, s.now())
}

// Silence mutes delivery for one alert for the given number of hours (1..MaxSilenceHours). An empty line stays in
// the inbox: silence is about notifications, not about pretending the problem is gone.
func (s *Service) Silence(ctx context.Context, id int64, hours int) (Alert, error) {
	if hours < 1 || hours > MaxSilenceHours {
		return Alert{}, fmt.Errorf("%w: hours must be between 1 and %d", ErrInvalid, MaxSilenceHours)
	}
	if s.Store == nil {
		return Alert{}, ErrNotFound
	}
	now := s.now()
	return s.Store.Silence(ctx, id, now.Add(time.Duration(hours)*time.Hour), now)
}

// Notifications returns the configured channel.
func (s *Service) Notifications(ctx context.Context) (NotificationSettings, error) {
	if s.Settings == nil {
		return NotificationSettings{MinSeverity: Warning}, nil
	}
	return s.Settings.Notifications(ctx)
}

// SetNotifications validates and stores the channel. The URL is never returned to the caller.
func (s *Service) SetNotifications(ctx context.Context, in NotificationSettings) (NotificationSettings, error) {
	if s.Settings == nil {
		return NotificationSettings{}, errors.New("health: notification settings are not available")
	}
	return s.Settings.SetNotifications(ctx, in, s.now())
}
