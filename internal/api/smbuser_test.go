package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/shares"
)

func smbHandler(acc shares.Accounts) (http.Handler, *strings.Builder) {
	var logs strings.Builder
	svc := &shares.Service{Store: &shares.Mem{}, Applier: &shares.MemoryApplier{}, Roots: []string{"/mnt"}, Accounts: acc}
	h := New(Options{Config: config.Default(), Log: slog.New(slog.NewTextHandler(&logs, nil)), Demo: true, Shares: svc,
		UI: fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}})
	return h, &logs
}

func put(h http.Handler, target, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPut, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://"+r.Host)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSMBPasswordSetAndStatus(t *testing.T) {
	h, logs := smbHandler(&shares.MemoryAccounts{})
	if w := do(h, "GET", "/api/v1/shares/smb-user", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"passwordSet":false`) {
		t.Fatalf("before: %d %s", w.Code, w.Body)
	}
	secret := "correct-horse-battery-9"
	if w := put(h, "/api/v1/shares/smb-user", `{"password":"`+secret+`"}`); w.Code != http.StatusNoContent {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/api/v1/shares/smb-user", nil); !strings.Contains(w.Body.String(), `"passwordSet":true`) {
		t.Fatalf("after: %s", w.Body)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("the password was logged:\n%s", logs)
	}
	if !strings.Contains(logs.String(), "smb password set") {
		t.Fatalf("no log line for the change:\n%s", logs)
	}
}

func TestSMBPasswordValidationAndAvailability(t *testing.T) {
	h, _ := smbHandler(&shares.MemoryAccounts{})
	for name, body := range map[string]string{"short": `{"password":"short"}`, "newline": `{"password":"long-enough\nsecond"}`, "missing": `{}`, "unknown field": `{"password":"long-enough-1","user":"root"}`} {
		w := put(h, "/api/v1/shares/smb-user", body)
		if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d: %s", name, w.Code, w.Body)
		}
	}
	// no way to name another account: the user comes from the session only
	h2, _ := smbHandler(nil)
	if w := put(h2, "/api/v1/shares/smb-user", `{"password":"long-enough-1"}`); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("without accounts: %d %s", w.Code, w.Body)
	}
	if w := do(h2, "GET", "/api/v1/shares/smb-user", nil); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status without accounts: %d", w.Code)
	}
}

func TestSMBRoutesNeedASession(t *testing.T) {
	// outside demo mode the default-deny middleware answers 401 before any handler runs
	svc := &shares.Service{Accounts: &shares.MemoryAccounts{}}
	h := New(Options{Config: config.Default(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Shares: svc,
		UI: fstest.MapFS{"index.html": {Data: []byte("x")}}})
	if w := do(h, "GET", "/api/v1/shares/smb-user", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("GET: %d", w.Code)
	}
	if w := put(h, "/api/v1/shares/smb-user", `{"password":"long-enough-1"}`); w.Code != http.StatusUnauthorized && w.Code != http.StatusForbidden {
		t.Fatalf("PUT: %d", w.Code)
	}
}
