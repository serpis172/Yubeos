package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/health"
	"github.com/serpis172/Yubeos/internal/journal"
)

func newAlertsHandler(t *testing.T) (http.Handler, *health.Service) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	svc := &health.Service{Store: &health.SQLStore{SQL: d.DB}, Settings: health.SQLSettings{SQL: d.DB},
		RuleStore: health.SQLRules{SQL: d.DB}, SMTP: health.SQLSMTP{SQL: d.DB}, Log: quietLogger()}
	collect := func(context.Context) ([]health.Observation, error) {
		return []health.Observation{
			{Kind: "pool", Subject: "backup", Health: "DEGRADED", CapacityPct: 97},
			{Kind: "disk", Subject: "ata-SDD", SMARTFailed: true},
		}, nil
	}
	cfg := config.Default()
	h := New(Options{Config: cfg, Log: quietLogger(), Demo: true, UI: testUI(), Alerts: svc, AlertsCollect: collect, Logs: journal.Demo{}})
	return h, svc
}

func doBody(h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, bytes.NewReader([]byte(body)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAlertsInboxLifecycle(t *testing.T) {
	h, _ := newAlertsHandler(t)

	w := do(h, "GET", "/api/v1/alerts", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("empty inbox: %d %s", w.Code, w.Body)
	}

	w = do(h, "POST", "/api/v1/alerts/check", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	var sync health.SyncResult
	if err := json.Unmarshal(w.Body.Bytes(), &sync); err != nil || sync.Opened != 3 {
		t.Fatalf("check = %+v, %v", sync, err)
	}

	w = do(h, "GET", "/api/v1/alerts", nil)
	var page alertList
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 || page.Summary.Open != 3 || page.Summary.Critical < 2 {
		t.Fatalf("inbox = %+v", page)
	}
	id := page.Items[0].ID

	w = doBody(h, "POST", "/api/v1/alerts/"+itoa(id)+"/ack", "")
	if w.Code != http.StatusOK {
		t.Fatalf("ack: %d %s", w.Code, w.Body)
	}
	var ack health.Alert
	if err := json.Unmarshal(w.Body.Bytes(), &ack); err != nil || ack.State != health.StateAcknowledged || ack.AcknowledgedBy != "demo" {
		t.Fatalf("ack = %+v, %v", ack, err)
	}
	if w := doBody(h, "POST", "/api/v1/alerts/"+itoa(id)+"/ack", ""); w.Code != http.StatusConflict {
		t.Fatalf("second ack = %d, want 409", w.Code)
	}

	w = doBody(h, "POST", "/api/v1/alerts/"+itoa(id)+"/silence", `{"hours":24}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "silencedUntil") {
		t.Fatalf("silence: %d %s", w.Code, w.Body)
	}
	if w := doBody(h, "POST", "/api/v1/alerts/"+itoa(id)+"/silence", `{"hours":0}`); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("silence 0h = %d, want 422", w.Code)
	}
	if w := doBody(h, "POST", "/api/v1/alerts/"+itoa(id)+"/silence", `{"hours":9999}`); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("silence 9999h = %d, want 422", w.Code)
	}
	if w := do(h, "POST", "/api/v1/alerts/abc/ack", nil); w.Code != http.StatusNotFound {
		t.Fatalf("bad id = %d, want 404", w.Code)
	}
	if w := do(h, "GET", "/api/v1/alerts?limit=-1", nil); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad limit = %d, want 422", w.Code)
	}
}

func TestNotificationSettingsNeverEchoTheWebhookURL(t *testing.T) {
	h, _ := newAlertsHandler(t)

	w := do(h, "GET", "/api/v1/settings/notifications", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"configured":false`) {
		t.Fatalf("defaults: %d %s", w.Code, w.Body)
	}
	w = doBody(h, "PUT", "/api/v1/settings/notifications", `{"webhookUrl":"https://ntfy.example/topic-S3CRET","minSeverity":"critical"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "S3CRET") {
		t.Fatalf("the response echoed the URL: %s", w.Body)
	}
	if !strings.Contains(w.Body.String(), `"host":"ntfy.example"`) || !strings.Contains(w.Body.String(), `"configured":true`) {
		t.Fatalf("put view = %s", w.Body)
	}
	w = do(h, "GET", "/api/v1/settings/notifications", nil)
	if strings.Contains(w.Body.String(), "S3CRET") || !strings.Contains(w.Body.String(), `"minSeverity":"critical"`) {
		t.Fatalf("get view = %s", w.Body)
	}

	if w := doBody(h, "PUT", "/api/v1/settings/notifications", `{"webhookUrl":"ftp://ntfy.example/x"}`); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("ftp scheme = %d, want 422", w.Code)
	}
	if w := doBody(h, "PUT", "/api/v1/settings/notifications", `{"minSeverity":"loud"}`); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad severity = %d, want 422", w.Code)
	}
	// An empty URL turns delivery off and keeps the severity.
	w = doBody(h, "PUT", "/api/v1/settings/notifications", `{"webhookUrl":""}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"configured":false`) || !strings.Contains(w.Body.String(), `"minSeverity":"critical"`) {
		t.Fatalf("disable = %d %s", w.Code, w.Body)
	}
}

func TestSMTPSettingsNeverEchoThePassword(t *testing.T) {
	h, _ := newAlertsHandler(t)
	w := do(h, "GET", "/api/v1/settings/smtp", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"configured":false`) {
		t.Fatalf("empty settings: %d %s", w.Code, w.Body)
	}
	body := `{"host":"mail.example.com","port":587,"from":"yubeos@example.com","to":["ops@example.com"],"username":"mailer","password":"hunter2","security":"starttls","minSeverity":"warning"}`
	w = doBody(h, "PUT", "/api/v1/settings/smtp", body)
	if w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "hunter2") {
		t.Fatalf("the save response leaked the password: %s", w.Body)
	}
	w = do(h, "GET", "/api/v1/settings/smtp", nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "hunter2") {
		t.Fatalf("the read response leaked the password: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"configured":true`) || !strings.Contains(w.Body.String(), `"ops@example.com"`) {
		t.Fatalf("saved settings not returned: %s", w.Body)
	}
	// Disabling it is the documented empty host, and must not require the secret again.
	w = doBody(h, "PUT", "/api/v1/settings/smtp", `{"host":""}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"configured":false`) {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
}

func TestUnitLogsHandler(t *testing.T) {
	h, _ := newAlertsHandler(t)
	w := do(h, "GET", "/api/v1/system/logs?unit=yubeosd&lines=2", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("logs: %d %s", w.Code, w.Body)
	}
	var out struct {
		Unit  string   `json:"unit"`
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Unit != "yubeosd" || len(out.Lines) != 2 {
		t.Fatalf("logs = %+v, %v", out, err)
	}
	if w := do(h, "GET", "/api/v1/system/logs?unit=sshd", nil); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("arbitrary unit = %d, want 422", w.Code)
	}

	// Without a reader the route answers 503 instead of an empty list that looks like an empty journal.
	bare := New(Options{Config: config.Default(), Log: quietLogger(), Demo: true, UI: testUI()})
	if w := do(bare, "GET", "/api/v1/system/logs?unit=yubeosd", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no reader = %d, want 503", w.Code)
	}
}

func TestAlertRuleSettingsAPI(t *testing.T) {
	h, _ := newAlertsHandler(t)
	w := do(h, "GET", "/api/v1/settings/alerts/rules", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"rule":"pool.capacity"`) ||
		!strings.Contains(w.Body.String(), `"defaultWarn":90`) {
		t.Fatalf("rules list: %d %s", w.Code, w.Body)
	}
	w = doBody(h, "PUT", "/api/v1/settings/alerts/rules/pool.capacity", `{"enabled":true,"warnThreshold":70,"critThreshold":85}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"warnThreshold":70`) {
		t.Fatalf("save rule: %d %s", w.Code, w.Body)
	}
	for _, bad := range []struct{ rule, body string }{
		{"pool.capacity", `{"enabled":true,"warnThreshold":90,"critThreshold":80}`},
		{"no.such.rule", `{"enabled":true}`},
		{"disk.smart", `{"enabled":true,"warnThreshold":1,"critThreshold":2}`},
	} {
		if w := doBody(h, "PUT", "/api/v1/settings/alerts/rules/"+bad.rule, bad.body); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid rule %s = %d, want 422: %s", bad.rule, w.Code, w.Body)
		}
	}
	// The saved thresholds are what the next evaluation uses: 80 % capacity is now a warning.
	h2, _ := newAlertsHandler(t)
	_ = doBody(h2, "PUT", "/api/v1/settings/alerts/rules/pool.capacity", `{"enabled":true,"warnThreshold":70,"critThreshold":85}`)
	w = do(h2, "POST", "/api/v1/alerts/check", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"opened":`) {
		t.Fatalf("check after rule change: %d %s", w.Code, w.Body)
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }
