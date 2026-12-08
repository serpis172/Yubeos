package health

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// httpClient is the subset of *http.Client the webhook needs; a type alias keeps the field injectable while the
// zero value still means "a real client".
type httpClient = http.Client

// NotificationSettings is the delivery channel: one webhook URL and the minimum severity to send.
type NotificationSettings struct {
	WebhookURL  string
	MinSeverity Severity
}

// SettingsStore persists the channel.
type SettingsStore interface {
	Notifications(ctx context.Context) (NotificationSettings, error)
	SetNotifications(ctx context.Context, in NotificationSettings, now time.Time) (NotificationSettings, error)
}

// NormalizeSettings trims and validates the channel. An empty URL disables delivery.
func NormalizeSettings(in NotificationSettings) (NotificationSettings, error) {
	in.WebhookURL = strings.TrimSpace(in.WebhookURL)
	if in.MinSeverity == "" {
		in.MinSeverity = Warning
	}
	if !in.MinSeverity.Valid() {
		return in, fmt.Errorf("%w: minSeverity must be warning or critical", ErrInvalid)
	}
	if in.WebhookURL == "" {
		return in, nil
	}
	if len(in.WebhookURL) > 2048 {
		return in, fmt.Errorf("%w: the webhook URL is longer than 2048 characters", ErrInvalid)
	}
	u, err := url.Parse(in.WebhookURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return in, fmt.Errorf("%w: the webhook URL must be an http(s):// URL", ErrInvalid)
	}
	return in, nil
}

// PublicSettings is what the API and the page may see. The URL itself is a secret (ntfy/Gotify/Slack put a token in
// it), so only its host is shown back.
type PublicSettings struct {
	Configured  bool     `json:"configured"`
	Host        string   `json:"host,omitempty"`
	MinSeverity Severity `json:"minSeverity"`
}

func (s NotificationSettings) Public() PublicSettings {
	out := PublicSettings{Configured: s.WebhookURL != "", MinSeverity: s.MinSeverity}
	if out.MinSeverity == "" {
		out.MinSeverity = Warning
	}
	if s.WebhookURL != "" {
		if u, err := url.Parse(s.WebhookURL); err == nil {
			out.Host = u.Host
		}
	}
	return out
}

// SQLSettings stores the channel in the single-row notification_settings table (migration 0013).
type SQLSettings struct{ SQL *sql.DB }

func (s SQLSettings) Notifications(ctx context.Context) (NotificationSettings, error) {
	var webhook, sev string
	err := s.SQL.QueryRowContext(ctx, `SELECT webhook_url, min_severity FROM notification_settings WHERE id = 1`).
		Scan(&webhook, &sev)
	if errors.Is(err, sql.ErrNoRows) {
		return NotificationSettings{MinSeverity: Warning}, nil
	}
	if err != nil {
		return NotificationSettings{}, err
	}
	if !Severity(sev).Valid() {
		sev = string(Warning)
	}
	return NotificationSettings{WebhookURL: webhook, MinSeverity: Severity(sev)}, nil
}

func (s SQLSettings) SetNotifications(ctx context.Context, in NotificationSettings, now time.Time) (NotificationSettings, error) {
	norm, err := NormalizeSettings(in)
	if err != nil {
		return NotificationSettings{}, err
	}
	_, err = s.SQL.ExecContext(ctx,
		`INSERT INTO notification_settings(id, webhook_url, min_severity, updated_at) VALUES(1, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET webhook_url = excluded.webhook_url, min_severity = excluded.min_severity,
		 updated_at = excluded.updated_at`, norm.WebhookURL, string(norm.MinSeverity), now.UnixMilli())
	if err != nil {
		return NotificationSettings{}, err
	}
	return norm, nil
}

// Webhook payload: one event, a stable shape an ntfy/Gotify/Slack-compatible endpoint or a script can read.
type webhookEvent struct {
	Event string `json:"event"`
	Alert Alert  `json:"alert"`
}

const webhookMaxBody = 8 << 10

// deliver sends one opened alert to every configured channel. sent is false when there is nothing to send (no
// channel, or an alert below every channel's minimum severity). When no channel accepted it, the first delivery error
// is returned so the poller logs it; one channel failing never stops the other.
func (s *Service) deliver(ctx context.Context, a Alert) (sent bool, err error) {
	if s.Settings == nil && s.SMTP == nil {
		return false, nil
	}
	var firstErr error
	if s.Settings != nil {
		ok, err := s.deliverWebhook(ctx, a)
		if err != nil {
			firstErr = err
		} else if ok {
			sent = true
		}
	}
	if s.SMTP != nil {
		ok, err := s.deliverSMTP(ctx, a)
		if err != nil && firstErr == nil {
			firstErr = err
		} else if ok {
			sent = true
		}
	}
	if sent {
		return true, nil
	}
	return false, firstErr
}

// deliverWebhook posts one opened alert to the configured webhook. sent is false when there is nothing to send (no
// channel, or an alert below the channel's minimum severity); a transport/5xx failure is retried with the backoff.
func (s *Service) deliverWebhook(ctx context.Context, a Alert) (sent bool, err error) {
	if s.Settings == nil {
		return false, nil
	}
	cfg, err := s.Settings.Notifications(ctx)
	if err != nil {
		return false, err
	}
	if cfg.WebhookURL == "" {
		return false, nil
	}
	if cfg.MinSeverity == Critical && a.Severity != Critical {
		return false, nil
	}
	body, err := json.Marshal(webhookEvent{Event: "alert.opened", Alert: a})
	if err != nil {
		return false, err
	}
	backoff := s.Backoff
	if backoff == nil {
		backoff = []time.Duration{time.Second, 4 * time.Second}
	}
	var last error
	for attempt := 0; attempt <= len(backoff); attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(backoff[attempt-1]):
			}
		}
		last = s.post(ctx, cfg.WebhookURL, body)
		if last == nil {
			return true, nil
		}
	}
	return false, last
}

func (s *Service) post(ctx context.Context, target string, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "yubeos-alerts")
	req.Header.Set("X-Yubeos-Event", "alert.opened")
	// The channel URL is the shared secret the receiver already knows (ntfy/Slack put a token in it): signing the body
	// with it lets a receiver refuse a forged alert without Yubeos storing and showing a second secret.
	mac := hmac.New(sha256.New, []byte(target))
	mac.Write(body)
	req.Header.Set("X-Yubeos-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	client := s.HTTP
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, webhookMaxBody))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("health: the webhook answered %s", resp.Status)
	}
	return nil
}
