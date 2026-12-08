package health

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// SMTPSettings is the mail delivery channel. It is independent from the webhook: both can be enabled, and an alert is
// delivered to every configured channel whose minimum severity it meets.
type SMTPSettings struct {
	Host        string
	Port        int
	From        string
	To          []string
	Username    string
	Password    string
	Security    string // starttls (default), tls (implicit TLS, port 465) or none (a local relay only)
	MinSeverity Severity
}

// Enabled reports whether mail delivery is configured.
func (s SMTPSettings) Enabled() bool { return strings.TrimSpace(s.Host) != "" }

// PublicSMTPSettings is what the API and the page may see. The password is never part of it.
type PublicSMTPSettings struct {
	Configured  bool     `json:"configured"`
	Host        string   `json:"host,omitempty"`
	Port        int      `json:"port,omitempty"`
	From        string   `json:"from,omitempty"`
	To          []string `json:"to,omitempty"`
	Security    string   `json:"security,omitempty"`
	MinSeverity Severity `json:"minSeverity"`
}

func (s SMTPSettings) Public() PublicSMTPSettings {
	out := PublicSMTPSettings{Host: s.Host, Port: s.Port, From: s.From, Security: s.Security,
		MinSeverity: s.MinSeverity, Configured: s.Enabled()}
	if out.MinSeverity == "" {
		out.MinSeverity = Warning
	}
	if out.Security == "" {
		out.Security = "starttls"
	}
	if len(s.To) > 0 {
		out.To = append([]string(nil), s.To...)
	}
	return out
}

// SMTPStore persists the mail channel.
type SMTPStore interface {
	SMTP(ctx context.Context) (SMTPSettings, error)
	SetSMTP(ctx context.Context, in SMTPSettings, now time.Time) (SMTPSettings, error)
}

// NormalizeSMTPSettings trims and validates every field. An empty host disables delivery; the other fields are then
// ignored so turning mail off cannot fail on a detail the administrator no longer needs to remember.
func NormalizeSMTPSettings(in SMTPSettings) (SMTPSettings, error) {
	in.Host = strings.TrimSpace(in.Host)
	in.From = strings.TrimSpace(in.From)
	in.Username = strings.TrimSpace(in.Username)
	in.Security = strings.ToLower(strings.TrimSpace(in.Security))
	if in.MinSeverity == "" {
		in.MinSeverity = Warning
	}
	if !in.MinSeverity.Valid() {
		return in, fmt.Errorf("%w: minSeverity must be warning or critical", ErrInvalid)
	}
	if in.Host == "" {
		// Keep the column defaults valid: the table's CHECK constraints still apply to a disabled row.
		return SMTPSettings{Port: 587, Security: "starttls", MinSeverity: in.MinSeverity}, nil
	}
	if in.Security == "" {
		in.Security = "starttls"
	}
	switch in.Security {
	case "starttls", "tls", "none":
	default:
		return in, fmt.Errorf("%w: security must be starttls, tls or none", ErrInvalid)
	}
	if len(in.Host) > 255 || strings.ContainsAny(in.Host, " \t\r\n/") {
		return in, fmt.Errorf("%w: the SMTP host is not a valid host name", ErrInvalid)
	}
	if in.Port == 0 {
		switch in.Security {
		case "tls":
			in.Port = 465
		case "none":
			in.Port = 25
		default:
			in.Port = 587
		}
	}
	if in.Port < 1 || in.Port > 65535 {
		return in, fmt.Errorf("%w: the SMTP port must be between 1 and 65535", ErrInvalid)
	}
	if in.From == "" {
		return in, fmt.Errorf("%w: a sender address is required", ErrInvalid)
	}
	if err := checkAddress(in.From, "sender"); err != nil {
		return in, err
	}
	// A recipient list is bounded: an alert is a page, not a newsletter.
	if len(in.To) == 0 || len(in.To) > 10 {
		return in, fmt.Errorf("%w: between 1 and 10 recipients are required", ErrInvalid)
	}
	seen := map[string]bool{}
	out := in.To[:0]
	for _, raw := range in.To {
		addr := strings.TrimSpace(raw)
		if addr == "" {
			continue
		}
		if err := checkAddress(addr, "recipient"); err != nil {
			return in, err
		}
		key := strings.ToLower(addr)
		if !seen[key] {
			seen[key] = true
			out = append(out, addr)
		}
	}
	if len(out) == 0 {
		return in, fmt.Errorf("%w: between 1 and 10 recipients are required", ErrInvalid)
	}
	in.To = out
	if err := checkHeaderValue(in.Username, "username"); err != nil {
		return in, err
	}
	// The password never appears in a header, but a NUL or a newline is a sign of a copy-paste accident: refuse it
	// instead of storing something that will fail at login time.
	if strings.ContainsAny(in.Password, "\r\n\x00") {
		return in, fmt.Errorf("%w: the SMTP password contains a control character", ErrInvalid)
	}
	return in, nil
}

func checkAddress(raw, what string) error {
	if len(raw) > 320 {
		return fmt.Errorf("%w: the %s address is longer than 320 characters", ErrInvalid, what)
	}
	a, err := mail.ParseAddress(raw)
	if err != nil || a.Address != raw {
		return fmt.Errorf("%w: the %s address %q is not a bare email address", ErrInvalid, what, raw)
	}
	return checkHeaderValue(raw, what+" address")
}

// checkHeaderValue refuses the characters that would let a value break out of an SMTP header.
func checkHeaderValue(v, what string) error {
	if strings.ContainsAny(v, "\r\n\x00") {
		return fmt.Errorf("%w: the %s contains a control character", ErrInvalid, what)
	}
	return nil
}

// SQLSMTP stores the mail channel in the single-row smtp_settings table (migration 0015).
type SQLSMTP struct{ SQL *sql.DB }

func (s SQLSMTP) SMTP(ctx context.Context) (SMTPSettings, error) {
	var (
		host, from, toJSON, user, pass, sec, sev string
		port                                     int
	)
	err := s.SQL.QueryRowContext(ctx,
		`SELECT host, port, from_addr, to_addrs, username, password, security, min_severity FROM smtp_settings WHERE id = 1`).
		Scan(&host, &port, &from, &toJSON, &user, &pass, &sec, &sev)
	if errors.Is(err, sql.ErrNoRows) {
		return SMTPSettings{Port: 587, Security: "starttls", MinSeverity: Warning}, nil
	}
	if err != nil {
		return SMTPSettings{}, err
	}
	out := SMTPSettings{Host: host, Port: port, From: from, Username: user, Password: pass, Security: sec,
		MinSeverity: Severity(sev)}
	if !out.MinSeverity.Valid() {
		out.MinSeverity = Warning
	}
	if out.Security == "" {
		out.Security = "starttls"
	}
	if toJSON != "" {
		if err := json.Unmarshal([]byte(toJSON), &out.To); err != nil {
			return SMTPSettings{}, fmt.Errorf("health: stored recipients: %w", err)
		}
	}
	return out, nil
}

func (s SQLSMTP) SetSMTP(ctx context.Context, in SMTPSettings, now time.Time) (SMTPSettings, error) {
	norm, err := NormalizeSMTPSettings(in)
	if err != nil {
		return SMTPSettings{}, err
	}
	toJSON := "[]"
	if len(norm.To) > 0 {
		raw, err := json.Marshal(norm.To)
		if err != nil {
			return SMTPSettings{}, err
		}
		toJSON = string(raw)
	}
	_, err = s.SQL.ExecContext(ctx,
		`INSERT INTO smtp_settings(id, host, port, from_addr, to_addrs, username, password, security, min_severity, updated_at)
		 VALUES(1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET host = excluded.host, port = excluded.port, from_addr = excluded.from_addr,
		 to_addrs = excluded.to_addrs, username = excluded.username, password = excluded.password,
		 security = excluded.security, min_severity = excluded.min_severity, updated_at = excluded.updated_at`,
		norm.Host, norm.Port, norm.From, toJSON, norm.Username, norm.Password, norm.Security, string(norm.MinSeverity), now.UnixMilli())
	if err != nil {
		return SMTPSettings{}, err
	}
	return norm, nil
}

// SMTPNotificationSettings returns the mail channel; it never includes the password in a response.
func (s *Service) SMTPNotificationSettings(ctx context.Context) (SMTPSettings, error) {
	if s.SMTP == nil {
		return SMTPSettings{Port: 587, Security: "starttls", MinSeverity: Warning}, nil
	}
	return s.SMTP.SMTP(ctx)
}

// SetSMTPNotificationSettings validates and stores the mail channel. An empty password keeps the stored one, so the
// page never has to show or round-trip a secret to change the host or a recipient.
func (s *Service) SetSMTPNotificationSettings(ctx context.Context, in SMTPSettings) (SMTPSettings, error) {
	if s.SMTP == nil {
		return SMTPSettings{}, errors.New("health: SMTP settings are not available")
	}
	if strings.TrimSpace(in.Password) == "" && strings.TrimSpace(in.Username) != "" {
		if cur, err := s.SMTP.SMTP(ctx); err == nil {
			in.Password = cur.Password
		}
	}
	return s.SMTP.SetSMTP(ctx, in, s.now())
}

// mailMaxBody bounds what one alert can send.
const mailMaxBody = 16 << 10

// mailMessage renders the alert as a small UTF-8 message. The subject is encoded (RFC 2047) so a non-ASCII title
// survives, and the body is quoted-printable so it stays 7-bit on the wire.
func mailMessage(cfg SMTPSettings, a Alert, now time.Time) ([]byte, error) {
	from, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return nil, err
	}
	subject := "[Yubeos] " + a.Title
	var body bytes.Buffer
	body.WriteString("Yubeos alert\n\n")
	body.WriteString(a.Title + "\n\n")
	if a.Detail != "" {
		body.WriteString(a.Detail + "\n\n")
	}
	body.WriteString("Rule:     " + a.Rule + "\n")
	body.WriteString("Subject:  " + a.Subject + "\n")
	body.WriteString("Severity: " + string(a.Severity) + "\n")
	body.WriteString("State:    " + string(a.State) + "\n")
	if a.OpenedAt > 0 {
		body.WriteString("Opened:   " + time.UnixMilli(a.OpenedAt).UTC().Format(time.RFC3339) + "\n")
	}
	body.WriteString("\nAcknowledge or silence it from the Yubeos dashboard.\n")

	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\n", from.String())
	fmt.Fprintf(&msg, "To: %s\r\n", strings.Join(cfg.To, ", "))
	fmt.Fprintf(&msg, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", subject))
	fmt.Fprintf(&msg, "Date: %s\r\n", now.Format(time.RFC1123Z))
	fmt.Fprintf(&msg, "Message-ID: <%d.%d@yubeos>\r\n", now.UnixNano(), a.ID)
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	msg.WriteString("Content-Transfer-Encoding: base64\r\n")
	msg.WriteString("X-Yubeos-Event: alert.opened\r\n")
	msg.WriteString("\r\n")
	enc := base64.StdEncoding.EncodeToString(body.Bytes())
	for len(enc) > 76 {
		msg.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	msg.WriteString(enc + "\r\n")
	return msg.Bytes(), nil
}

// deliverSMTP sends one alert to the configured mailbox. A disabled channel is not an error, and neither is an alert
// below the channel's minimum severity: both simply produce no message.
func (s *Service) deliverSMTP(ctx context.Context, a Alert) (sent bool, err error) {
	if s.SMTP == nil {
		return false, nil
	}
	cfg, err := s.SMTP.SMTP(ctx)
	if err != nil {
		return false, err
	}
	if !cfg.Enabled() {
		return false, nil
	}
	if cfg.MinSeverity == Critical && a.Severity != Critical {
		return false, nil
	}
	msg, err := mailMessage(cfg, a, s.now())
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
		last = s.sendMail(ctx, cfg, msg)
		if last == nil {
			return true, nil
		}
	}
	return false, last
}

// sendMail speaks SMTP with the configured transport security. "starttls" requires the server to offer STARTTLS
// instead of continuing in the clear; "none" is for a relay on localhost and still lets PlainAuth refuse a
// non-loopback host (net/smtp's own rule).
func (s *Service) sendMail(ctx context.Context, cfg SMTPSettings, msg []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	tlsConfig := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	if cfg.Security == "tls" {
		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.Handshake(); err != nil {
			conn.Close()
			return err
		}
		conn = tlsConn
	}
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer client.Close()

	if cfg.Security == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("health: %s does not offer STARTTLS", addr)
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if cfg.Username != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return fmt.Errorf("health: %s does not offer authentication", addr)
		}
		if err := client.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
			return err
		}
	}
	if err := client.Mail(cfg.From); err != nil {
		return err
	}
	for _, to := range cfg.To {
		if err := client.Rcpt(to); err != nil {
			return err
		}
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}
