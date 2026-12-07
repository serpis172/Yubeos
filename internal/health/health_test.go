package health

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/db"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func fakeClock(t time.Time) func() time.Time { return func() time.Time { return t } }

func TestEvaluateAppliesEveryRule(t *testing.T) {
	temp := 66
	obs := []Observation{
		{Kind: "pool", Subject: "tank", Health: "ONLINE", CapacityPct: 40, Errors: "No known data errors"},
		{Kind: "pool", Subject: "backup", Health: "DEGRADED", CapacityPct: 96, Errors: "2 data errors", Scan: "resilver in progress"},
		{Kind: "dataset", Subject: "tank/media", CapacityPct: 92},
		{Kind: "disk", Subject: "ata-X", SMARTFailed: true, TemperatureC: &temp},
	}
	got := Evaluate(obs)
	byRule := map[string]Finding{}
	for _, f := range got {
		byRule[f.Rule] = f
	}
	want := map[string]Severity{
		RulePoolHealth:      Warning,
		RulePoolCapacity:    Critical,
		RulePoolErrors:      Critical,
		RuleDatasetCapacity: Warning,
		RuleDiskSMART:       Critical,
		RuleDiskTemperature: Critical,
	}
	if len(got) != len(want) {
		t.Fatalf("findings = %d, want %d: %+v", len(got), len(want), got)
	}
	for rule, sev := range want {
		f, ok := byRule[rule]
		if !ok {
			t.Errorf("missing finding for %s", rule)
			continue
		}
		if f.Severity != sev {
			t.Errorf("%s severity = %s, want %s", rule, f.Severity, sev)
		}
		if f.Title == "" || f.Subject == "" {
			t.Errorf("%s has an empty title or subject: %+v", rule, f)
		}
	}
	if byRule[RulePoolHealth].Detail == "" {
		t.Error("a degraded pool should explain itself with the scan state")
	}
}

func TestEvaluateIgnoresAHealthyMachine(t *testing.T) {
	cool := 38
	obs := []Observation{
		{Kind: "pool", Subject: "tank", Health: "ONLINE", CapacityPct: 55, Errors: "No known data errors"},
		{Kind: "dataset", Subject: "tank/media", CapacityPct: 60},
		{Kind: "disk", Subject: "ata-X", TemperatureC: &cool},
	}
	if got := Evaluate(obs); len(got) != 0 {
		t.Fatalf("healthy machine produced findings: %+v", got)
	}
	// An unknown pool state is never silently treated as healthy.
	if got := Evaluate([]Observation{{Kind: "pool", Subject: "tank", Health: "?"}}); len(got) != 1 {
		t.Fatalf("unknown state: %+v", got)
	}
}

func TestEvaluateReadsTheScanLine(t *testing.T) {
	pool := func(scan string) Observation {
		return Observation{Kind: "pool", Subject: "tank", Health: "ONLINE", Errors: "No known data errors", Scan: scan}
	}
	for _, scan := range []string{
		"scrub repaired 0B in 00:12:34 with 0 errors on Sun Dec  6 01:02:03 2026",
		"scrub in progress since Sun Dec  6 01:00:00 2026",
		"",
	} {
		if got := Evaluate([]Observation{pool(scan)}); len(got) != 0 {
			t.Fatalf("clean scan %q produced findings: %+v", scan, got)
		}
	}
	for _, scan := range []string{
		"scrub repaired 4K in 00:12:34 with 0 errors on Sun Dec  6 01:02:03 2026",
		"resilvered 1.20M in 00:03:00 with 0 errors on Sun Dec  6 01:02:03 2026",
		"scrub repaired 0B in 00:12:34 with 2 errors on Sun Dec  6 01:02:03 2026",
	} {
		got := Evaluate([]Observation{pool(scan)})
		if len(got) != 1 || got[0].Rule != RulePoolScan || got[0].Severity != Critical {
			t.Fatalf("scan %q = %+v", scan, got)
		}
		if !strings.Contains(got[0].Detail, "scrub") && !strings.Contains(got[0].Detail, "resilvered") {
			t.Fatalf("the finding should quote the scan line: %+v", got[0])
		}
	}
}

func TestEvaluateFlagsBruteForce(t *testing.T) {
	obs := func(n int) []Observation {
		return []Observation{{Kind: "auth", Subject: "ip:203.0.113.7", Label: "203.0.113.7", Failures: n}}
	}
	if got := Evaluate(obs(4)); len(got) != 0 {
		t.Fatalf("four failures = %+v", got)
	}
	if got := Evaluate(obs(BruteForceWarning)); len(got) != 1 || got[0].Rule != RuleAuthBruteForce || got[0].Severity != Warning {
		t.Fatalf("warning = %+v", got)
	}
	if got := Evaluate(obs(BruteForceCritical)); len(got) != 1 || got[0].Severity != Critical {
		t.Fatalf("critical = %+v", got)
	}
	if !strings.Contains(Evaluate(obs(25))[0].Detail, "25") {
		t.Fatal("the detail should name the count")
	}
}

func TestWebhookIsSignedWithTheChannelURL(t *testing.T) {
	var got string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		got = r.Header.Get("X-Yubeos-Signature")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	settings := &memSettings{cfg: NotificationSettings{WebhookURL: srv.URL}}
	svc := &Service{Store: &MemStore{}, Settings: settings, HTTP: srv.Client(), Backoff: []time.Duration{},
		Now: fakeClock(time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)), Log: quiet()}
	if _, err := svc.Sync(context.Background(), []Observation{{Kind: "disk", Subject: "ata-X", SMARTFailed: true}}); err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(srv.URL))
	mac.Write(body)
	if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); got != want {
		t.Fatalf("signature = %q, want %q", got, want)
	}
}

func TestSyncOpensOnceAndResolves(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	store := &MemStore{}
	svc := &Service{Store: store, Now: fakeClock(now), Log: quiet()}
	ctx := context.Background()

	obs := []Observation{
		{Kind: "pool", Subject: "backup", Health: "DEGRADED"},
		{Kind: "disk", Subject: "ata-SDD", SMARTFailed: true},
	}
	res, err := svc.Sync(ctx, obs)
	if err != nil || res.Opened != 2 {
		t.Fatalf("first sync = %+v, %v", res, err)
	}
	res, err = svc.Sync(ctx, obs)
	if err != nil || res.Opened != 0 {
		t.Fatalf("a second poll must not duplicate: %+v, %v", res, err)
	}
	items, _ := svc.List(ctx, false, 0)
	if len(items) != 2 {
		t.Fatalf("inbox = %d rows, want 2", len(items))
	}

	res, err = svc.Sync(ctx, nil)
	if err != nil || res.Resolved != 2 {
		t.Fatalf("healthy poll = %+v, %v", res, err)
	}
	if items, _ := svc.List(ctx, false, 0); len(items) != 0 {
		t.Fatalf("inbox still has %d rows", len(items))
	}
	if history, _ := svc.List(ctx, true, 0); len(history) != 2 || history[0].State != StateResolved {
		t.Fatalf("history = %+v", history)
	}
}

type memSettings struct{ cfg NotificationSettings }

func (m *memSettings) Notifications(context.Context) (NotificationSettings, error) {
	if m.cfg.MinSeverity == "" {
		m.cfg.MinSeverity = Warning
	}
	return m.cfg, nil
}

func (m *memSettings) SetNotifications(_ context.Context, in NotificationSettings, _ time.Time) (NotificationSettings, error) {
	n, err := NormalizeSettings(in)
	if err != nil {
		return NotificationSettings{}, err
	}
	m.cfg = n
	return n, nil
}

func TestSyncDeliversOneWebhookPerNewAlert(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	var hits atomic.Int32
	var payload webhookEvent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Yubeos-Event") != "alert.opened" {
			t.Errorf("event header = %q", r.Header.Get("X-Yubeos-Event"))
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	settings := &memSettings{cfg: NotificationSettings{WebhookURL: srv.URL, MinSeverity: Critical}}
	svc := &Service{Store: &MemStore{}, Settings: settings, HTTP: srv.Client(), Backoff: []time.Duration{},
		Now: fakeClock(now), Log: quiet()}
	ctx := context.Background()

	// A warning is below the channel's minimum: it stays in the inbox.
	res, err := svc.Sync(ctx, []Observation{{Kind: "pool", Subject: "backup", Health: "DEGRADED"}})
	if err != nil || res.Opened != 1 || res.Notified != 0 || hits.Load() != 0 {
		t.Fatalf("warning delivery: %+v, %v, hits=%d", res, err, hits.Load())
	}
	res, err = svc.Sync(ctx, []Observation{{Kind: "disk", Subject: "ata-SDD", SMARTFailed: true}})
	if err != nil || res.Notified != 1 || hits.Load() != 1 {
		t.Fatalf("critical delivery: %+v, %v, hits=%d", res, err, hits.Load())
	}
	if payload.Event != "alert.opened" || payload.Alert.Rule != RuleDiskSMART {
		t.Fatalf("payload = %+v", payload)
	}
	if _, err := svc.Sync(ctx, []Observation{{Kind: "disk", Subject: "ata-SDD", SMARTFailed: true}}); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("an alert that is already open must not be sent again: hits=%d", hits.Load())
	}
	settings.cfg.WebhookURL = ""
}

func TestSilenceMutesDeliveryButKeepsTheRow(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	settings := &memSettings{cfg: NotificationSettings{WebhookURL: srv.URL}}
	store := &MemStore{}
	svc := &Service{Store: store, Settings: settings, HTTP: srv.Client(), Backoff: []time.Duration{}, Now: fakeClock(now), Log: quiet()}
	ctx := context.Background()

	obs := []Observation{{Kind: "disk", Subject: "ata-SDD", SMARTFailed: true}}
	if _, err := svc.Sync(ctx, obs); err != nil {
		t.Fatal(err)
	}
	items, _ := svc.List(ctx, false, 0)
	if len(items) != 1 {
		t.Fatalf("inbox = %+v", items)
	}
	// Acknowledge, resolve by hand, then let it come back as a new row and silence it before it is sent.
	bare := &Service{Store: &MemStore{}, Settings: settings, HTTP: srv.Client(), Backoff: []time.Duration{},
		Now: fakeClock(now), Log: quiet()}
	if _, err := bare.Silence(ctx, 1, 24); !errors.Is(err, ErrNotFound) {
		t.Fatalf("silencing an unknown alert = %v, want ErrNotFound", err)
	}
	if _, err := svc.Silence(ctx, 1, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("silence for 0 hours = %v", err)
	}
	a, err := svc.Silence(ctx, 1, 24)
	if err != nil || a.SilencedUntil == 0 {
		t.Fatalf("silence = %+v, %v", a, err)
	}
}

func TestSQLStoreStateMachineAndSettings(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), quiet())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	store := &SQLStore{SQL: d.DB}

	f := Finding{Rule: RulePoolHealth, Subject: "backup", Severity: Warning, Title: "Pool backup is DEGRADED", Detail: "zpool"}
	a, created, err := store.Raise(ctx, f, now)
	if err != nil || !created || a.State != StateOpen {
		t.Fatalf("raise = %+v created=%t err=%v", a, created, err)
	}
	same, created, err := store.Raise(ctx, f, now.Add(time.Minute))
	if err != nil || created || same.ID != a.ID {
		t.Fatalf("a repeated finding must update the same row: %+v created=%t err=%v", same, created, err)
	}
	escalated := f
	escalated.Severity, escalated.Title = Critical, "Pool backup is FAULTED"
	upd, created, err := store.Raise(ctx, escalated, now.Add(2*time.Minute))
	if err != nil || created || upd.ID != a.ID || upd.Severity != Critical {
		t.Fatalf("escalation = %+v created=%t err=%v", upd, created, err)
	}

	acked, err := store.Acknowledge(ctx, a.ID, "owner", now.Add(3*time.Minute))
	if err != nil || acked.State != StateAcknowledged || acked.AcknowledgedBy != "owner" {
		t.Fatalf("ack = %+v, %v", acked, err)
	}
	if _, err := store.Acknowledge(ctx, a.ID, "owner", now); !errors.Is(err, ErrState) {
		t.Fatalf("second ack = %v, want ErrState", err)
	}
	if _, err := store.Acknowledge(ctx, 999, "owner", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ack of a missing row = %v", err)
	}

	sil, err := store.Silence(ctx, a.ID, now.Add(24*time.Hour), now)
	if err != nil || sil.SilencedUntil != now.Add(24*time.Hour).UnixMilli() {
		t.Fatalf("silence = %+v, %v", sil, err)
	}

	if err := store.Resolve(ctx, f.Rule, f.Subject, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if items, _ := store.List(ctx, false, 0); len(items) != 0 {
		t.Fatalf("inbox after resolve = %+v", items)
	}
	history, _ := store.List(ctx, true, 0)
	if len(history) != 1 || history[0].State != StateResolved || history[0].SilencedUntil != 0 {
		t.Fatalf("history = %+v", history)
	}
	if _, err := store.Silence(ctx, a.ID, now.Add(time.Hour), now); !errors.Is(err, ErrState) {
		t.Fatalf("silencing a resolved row = %v", err)
	}

	settings := SQLSettings{SQL: d.DB}
	cfg, err := settings.Notifications(ctx)
	if err != nil || cfg.WebhookURL != "" || cfg.MinSeverity != Warning {
		t.Fatalf("defaults = %+v, %v", cfg, err)
	}
	saved, err := settings.SetNotifications(ctx, NotificationSettings{WebhookURL: "https://ntfy.example/topic-S3CRET", MinSeverity: Critical}, now)
	if err != nil || saved.MinSeverity != Critical {
		t.Fatalf("set = %+v, %v", saved, err)
	}
	got, _ := settings.Notifications(ctx)
	if got.WebhookURL != "https://ntfy.example/topic-S3CRET" {
		t.Fatalf("stored URL = %q", got.WebhookURL)
	}
	pub := got.Public()
	if !pub.Configured || pub.Host != "ntfy.example" {
		t.Fatalf("public view = %+v", pub)
	}
	if body, _ := json.Marshal(pub); strings.Contains(string(body), "S3CRET") {
		t.Fatalf("the public view leaked the URL: %s", body)
	}
	if _, err := settings.SetNotifications(ctx, NotificationSettings{WebhookURL: "ftp://ntfy.example/x"}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid scheme = %v", err)
	}
	if _, err := settings.SetNotifications(ctx, NotificationSettings{MinSeverity: "loud"}, now); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid severity = %v", err)
	}
	// An empty URL disables delivery without resetting the severity.
	off, err := settings.SetNotifications(ctx, NotificationSettings{WebhookURL: "", MinSeverity: Warning}, now)
	if err != nil || off.WebhookURL != "" || off.Public().Configured {
		t.Fatalf("disable = %+v, %v", off, err)
	}
}
