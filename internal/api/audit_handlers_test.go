package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serpis172/Yubeos/internal/audit"
	"github.com/serpis172/Yubeos/internal/clock"
	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/db"
)

func newAuditHandler(t *testing.T) http.Handler {
	t.Helper()
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	al := audit.New(d, clock.NewFake(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)), discard)
	for _, a := range []string{"auth.login.ok", "auth.login.fail", "shares.apply"} {
		if err := al.Append(context.Background(), audit.Entry{Actor: "owner", Role: "admin", Action: a, Result: audit.OK,
			Params: map[string]any{"password": "hunter2"}}); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	return New(Options{Config: cfg, Log: discard, Demo: true, UI: testUI(), Audit: al})
}

func TestAuditViewerFiltersAndVerifiesTheChain(t *testing.T) {
	h := newAuditHandler(t)
	w := do(h, "GET", "/api/v1/audit?action=auth.login.fail", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	var page auditPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Action != "auth.login.fail" || !page.Chain.OK || page.Chain.Checked != 1 {
		t.Fatalf("unexpected page: %+v", page)
	}
	if strings.Contains(w.Body.String(), "hunter2") {
		t.Fatal("a secret leaked into the audit viewer")
	}
}

func TestAuditViewerPagination(t *testing.T) {
	h := newAuditHandler(t)
	w := do(h, "GET", "/api/v1/audit?limit=2", nil)
	var first auditPage
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Items) != 2 || first.NextCursor == "" {
		t.Fatalf("first page: %+v", first)
	}
	w = do(h, "GET", "/api/v1/audit?limit=2&cursor="+first.NextCursor, nil)
	var second auditPage
	if err := json.Unmarshal(w.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if len(second.Items) != 1 || second.NextCursor != "" {
		t.Fatalf("second page: %+v", second)
	}
	if second.Items[0].ID <= first.Items[1].ID {
		t.Fatalf("cursor did not advance: %d after %d", second.Items[0].ID, first.Items[1].ID)
	}
}

func TestAuditExportFormats(t *testing.T) {
	h := newAuditHandler(t)
	w := do(h, "GET", "/api/v1/audit?format=ndjson", nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("ndjson: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if cd := w.Header().Get("Content-Disposition"); !strings.Contains(cd, "yubeos-audit.ndjson") {
		t.Fatalf("download name: %q", cd)
	}
	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("ndjson lines = %d: %s", len(lines), w.Body)
	}
	var row audit.Row
	if err := json.Unmarshal([]byte(lines[0]), &row); err != nil || row.Action == "" {
		t.Fatalf("ndjson row: %v %s", err, lines[0])
	}

	w = do(h, "GET", "/api/v1/audit?format=csv", nil)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("csv: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	records, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	// The NDJSON export above is itself an audit event (`audit.export`), so the CSV holds the three seeded rows
	// plus that one; the header comes first.
	if len(records) != 5 || records[0][0] != "id" || records[1][6] != "auth.login.ok" {
		t.Fatalf("csv: %v", records)
	}
	if last := records[len(records)-1]; last[6] != "audit.export" {
		t.Fatalf("exporting the log must be audited, last row = %v", last)
	}
}

func TestAuditFilterValidation(t *testing.T) {
	h := newAuditHandler(t)
	for _, target := range []string{
		"/api/v1/audit?format=xml",
		"/api/v1/audit?cursor=nope",
		"/api/v1/audit?limit=0",
		"/api/v1/audit?from=yesterday",
	} {
		if w := do(h, "GET", target, nil); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d, want 422", target, w.Code)
		}
	}
}
