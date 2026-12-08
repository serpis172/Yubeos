package health

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
)

// fakeSMTP is a minimal server: enough of the protocol for net/smtp to complete one transaction, and it records what
// it received so a test can read the headers and the base64 body.
type fakeSMTP struct {
	ln   net.Listener
	mu   sync.Mutex
	msgs []string
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	t.Cleanup(func() { ln.Close() })
	go f.serve()
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.msgs...)
}

func (f *fakeSMTP) serve() {
	for {
		conn, err := f.ln.Accept()
		if err != nil {
			return
		}
		go f.handle(conn)
	}
}

func (f *fakeSMTP) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	reply := func(s string) {
		fmt.Fprintf(w, "%s\r\n", s)
		w.Flush()
	}
	reply("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			// No STARTTLS and no AUTH: the tests use security "none" without a username.
			reply("250-fake")
			reply("250 OK")
		case strings.HasPrefix(cmd, "MAIL FROM"), strings.HasPrefix(cmd, "RCPT TO"), strings.HasPrefix(cmd, "RSET"), cmd == "NOOP":
			reply("250 OK")
		case cmd == "DATA":
			reply("354 end with a dot")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(l, "\r\n") == "." {
					break
				}
				b.WriteString(l)
			}
			f.mu.Lock()
			f.msgs = append(f.msgs, b.String())
			f.mu.Unlock()
			reply("250 queued")
		case cmd == "QUIT":
			reply("221 bye")
			return
		default:
			reply("250 OK")
		}
	}
}

func testSMTPConfig(port int) SMTPSettings {
	return SMTPSettings{Host: "127.0.0.1", Port: port, From: "yubeos@example.com",
		To: []string{"admin@example.com"}, Security: "none", MinSeverity: Warning}
}

func TestNormalizeSMTPSettingsRejectsInjection(t *testing.T) {
	base := testSMTPConfig(0)
	if got, err := NormalizeSMTPSettings(base); err != nil || got.Port != 25 || got.Security != "none" {
		t.Fatalf("valid settings: %+v, %v", got, err)
	}
	// An empty host is the documented way to disable the channel; the other fields are then ignored.
	if got, err := NormalizeSMTPSettings(SMTPSettings{Host: "  "}); err != nil || got.Enabled() {
		t.Fatalf("disabled settings: %+v, %v", got, err)
	}
	cases := map[string]SMTPSettings{
		"header injection in the subject": {Host: "mail.example", From: "a@example.com\r\nBcc: x@evil", To: []string{"b@example.com"}},
		"recipient with a display name":   {Host: "mail.example", From: "a@example.com", To: []string{"Admin <b@example.com>"}},
		"too many recipients":             {Host: "mail.example", From: "a@example.com", To: []string{"a@x", "b@x", "c@x", "d@x", "e@x", "f@x", "g@x", "h@x", "i@x", "j@x", "k@x"}},
		"unknown transport":               {Host: "mail.example", From: "a@example.com", To: []string{"b@example.com"}, Security: "ssl"},
		"host with a slash":               {Host: "mail.example/path", From: "a@example.com", To: []string{"b@example.com"}},
		"port out of range":               {Host: "mail.example", Port: 70000, From: "a@example.com", To: []string{"b@example.com"}},
		"bad severity":                    {Host: "mail.example", From: "a@example.com", To: []string{"b@example.com"}, MinSeverity: "info"},
	}
	for name, in := range cases {
		if _, err := NormalizeSMTPSettings(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSQLSMTPRoundTripAndPasswordIsNotPublic(t *testing.T) {
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "y.db"), db.Migrations(), quiet())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	store := SQLSMTP{SQL: d.DB}
	now := time.Unix(1_800_000_000, 0)
	in := testSMTPConfig(587)
	in.Username, in.Password = "mailer", "s3cret"
	saved, err := store.SetSMTP(context.Background(), in, now)
	if err != nil || saved.Password != "s3cret" {
		t.Fatalf("save: %+v, %v", saved, err)
	}
	got, err := store.SMTP(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Host != in.Host || got.Port != 587 || got.Password != "s3cret" || len(got.To) != 1 || got.To[0] != "admin@example.com" {
		t.Fatalf("round trip = %+v", got)
	}
	pub := got.Public()
	if !pub.Configured || pub.From != in.From || len(pub.To) != 1 {
		t.Fatalf("public = %+v", pub)
	}
	// The password has no field in the public view at all; the point of the assertion is that saving an empty one
	// keeps the stored secret instead of clearing it.
	keep := in
	keep.Host, keep.Password = "mail2.example.com", ""
	svc := &Service{SMTP: store, Now: func() time.Time { return now }}
	if _, err := svc.SetSMTPNotificationSettings(context.Background(), keep); err != nil {
		t.Fatal(err)
	}
	after, _ := store.SMTP(context.Background())
	if after.Host != "mail2.example.com" || after.Password != "s3cret" {
		t.Fatalf("password was not kept: %+v", after)
	}
}

func TestSendMailDeliversOneMessage(t *testing.T) {
	fake := newFakeSMTP(t)
	svc := &Service{Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	cfg := testSMTPConfig(fake.port())
	a := Alert{ID: 7, Rule: RulePoolHealth, Subject: "tank", Severity: Warning, Title: "Pool tank is DEGRADED",
		Detail: "zpool reports the pool \"tank\" as DEGRADED.", State: StateOpen, OpenedAt: 1_799_999_000_000}
	msg, err := mailMessage(cfg, a, time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.sendMail(context.Background(), cfg, msg); err != nil {
		t.Fatalf("send: %v", err)
	}
	got := fake.received()
	if len(got) != 1 {
		t.Fatalf("messages = %d", len(got))
	}
	if !strings.Contains(got[0], "Subject: [Yubeos] Pool tank is DEGRADED") || !strings.Contains(got[0], "X-Yubeos-Event: alert.opened") {
		t.Fatalf("headers:\n%s", got[0])
	}
	// The body is base64 after the blank line; decode it to prove the detail and the rule are in the mail.
	parts := strings.SplitN(got[0], "\r\n\r\n", 2)
	if len(parts) != 2 {
		t.Fatalf("no body separator:\n%s", got[0])
	}
	raw := strings.ReplaceAll(parts[1], "\r\n", "")
	body, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("body is not base64: %v\n%s", err, raw)
	}
	if !strings.Contains(string(body), "Rule:     pool.health") || !strings.Contains(string(body), "DEGRADED") {
		t.Fatalf("body:\n%s", body)
	}
}

func TestDeliverSMTPRespectsSeverityAndRetries(t *testing.T) {
	fake := newFakeSMTP(t)
	svc := &Service{SMTP: staticSMTP{cfg: testSMTPConfig(fake.port())},
		Now: func() time.Time { return time.Now() }, Backoff: []time.Duration{}}
	warning := Alert{ID: 1, Title: "Pool is 92% full", Severity: Warning, State: StateOpen}
	if sent, err := svc.deliverSMTP(context.Background(), warning); err != nil || !sent {
		t.Fatalf("warning: %v %v", sent, err)
	}
	criticalOnly := testSMTPConfig(fake.port())
	criticalOnly.MinSeverity = Critical
	svc.SMTP = staticSMTP{cfg: criticalOnly}
	if sent, err := svc.deliverSMTP(context.Background(), warning); err != nil || sent {
		t.Fatalf("a critical-only channel sent a warning: %v %v", sent, err)
	}
	if sent, err := svc.deliverSMTP(context.Background(), Alert{ID: 2, Title: "Disk failed", Severity: Critical, State: StateOpen}); err != nil || !sent {
		t.Fatalf("critical: %v %v", sent, err)
	}
	// An unreachable server is an error, not a silent drop: the alert must stay un-notified so the reason is logged.
	dead := testSMTPConfig(1)
	svc.SMTP = staticSMTP{cfg: dead}
	if _, err := svc.deliverSMTP(context.Background(), warning); err == nil {
		t.Fatal("expected an error from an unreachable server")
	}
	if n := len(fake.received()); n != 2 {
		t.Fatalf("messages = %d, want 2", n)
	}
}

type staticSMTP struct{ cfg SMTPSettings }

func (s staticSMTP) SMTP(context.Context) (SMTPSettings, error) { return s.cfg, nil }
func (s staticSMTP) SetSMTP(_ context.Context, in SMTPSettings, _ time.Time) (SMTPSettings, error) {
	return in, nil
}
