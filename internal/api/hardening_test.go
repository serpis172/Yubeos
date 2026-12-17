package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func doHardened(h http.Handler, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPreferencesETagAndIfMatch(t *testing.T) {
	f := newFlow(t, "none", nil)
	f.enrol("bob", flowPW)
	w, m := f.login("bob", flowPW)
	if w.Code != http.StatusOK {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	ck := cookieOf(w).Value
	get := func() *httptest.ResponseRecorder { return f.do("GET", "/api/v1/me/preferences", nil, withCookie(ck)) }
	first := get()
	if first.Code != http.StatusOK {
		t.Fatalf("get preferences: %d %s", first.Code, first.Body)
	}
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("GET /me/preferences must return an ETag")
	}
	var prefs map[string]any
	if err := json.Unmarshal(first.Body.Bytes(), &prefs); err != nil {
		t.Fatal(err)
	}
	prefs["theme"] = "yubeos-light"
	put := func(ifMatch string) *httptest.ResponseRecorder {
		opts := []reqOpt{withCookie(ck), withCSRF(m.CSRF)}
		if ifMatch != "" {
			opts = append(opts, withHeader("If-Match", ifMatch))
		}
		return f.do("PUT", "/api/v1/me/preferences", prefs, opts...)
	}
	stale := put(`"stale"`)
	if stale.Code != http.StatusPreconditionFailed || problemType(t, stale) != "precondition-failed" {
		t.Fatalf("stale If-Match = %d %s, want 412", stale.Code, stale.Body)
	}
	after := get()
	if after.Header().Get("ETag") != etag || strings.Contains(after.Body.String(), "yubeos-light") {
		t.Fatalf("a refused write changed the resource: %s", after.Body)
	}
	ok := put(etag)
	if ok.Code != http.StatusOK {
		t.Fatalf("matching If-Match = %d: %s", ok.Code, ok.Body)
	}
	if next := ok.Header().Get("ETag"); next == "" || next == etag {
		t.Fatalf("a successful write must return the new ETag, got %q", next)
	}
	now := get()
	if now.Header().Get("ETag") == etag || !strings.Contains(now.Body.String(), "yubeos-light") {
		t.Fatalf("the matching write was not applied: %s", now.Body)
	}
	// Without If-Match the write still works (the header is opt-in).
	prefs["theme"] = "yubeos-blue"
	if w := put(""); w.Code != http.StatusOK {
		t.Fatalf("write without If-Match = %d: %s", w.Code, w.Body)
	}
}

func TestSettingsETagAndIfMatch(t *testing.T) {
	h, _ := newAlertsHandler(t)
	w := do(h, "GET", "/api/v1/settings/notifications", nil)
	if w.Code != http.StatusOK || w.Header().Get("ETag") == "" {
		t.Fatalf("GET notifications = %d etag=%q", w.Code, w.Header().Get("ETag"))
	}
	etag := w.Header().Get("ETag")
	stale := doHardened(h, "PUT", "/api/v1/settings/notifications", `{"minSeverity":"critical"}`, map[string]string{"If-Match": `"old"`})
	if stale.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale notifications = %d, want 412", stale.Code)
	}
	if g := do(h, "GET", "/api/v1/settings/notifications", nil); g.Header().Get("ETag") != etag {
		t.Fatal("a refused write changed the notification settings")
	}
	ok := doHardened(h, "PUT", "/api/v1/settings/notifications", `{"minSeverity":"critical"}`, map[string]string{"If-Match": etag})
	if ok.Code != http.StatusOK || ok.Header().Get("ETag") == "" || ok.Header().Get("ETag") == etag {
		t.Fatalf("matching notifications = %d etag=%q body=%s", ok.Code, ok.Header().Get("ETag"), ok.Body)
	}

	sm := do(h, "GET", "/api/v1/settings/smtp", nil)
	if sm.Code != http.StatusOK || sm.Header().Get("ETag") == "" {
		t.Fatalf("GET smtp = %d etag=%q", sm.Code, sm.Header().Get("ETag"))
	}
	body := `{"host":"mail.example.com","port":587,"from":"y@example.com","to":["o@example.com"],"security":"starttls","minSeverity":"warning"}`
	if r := doHardened(h, "PUT", "/api/v1/settings/smtp", body, map[string]string{"If-Match": `"old"`}); r.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale smtp = %d, want 412", r.Code)
	}
	if r := doHardened(h, "PUT", "/api/v1/settings/smtp", body, map[string]string{"If-Match": sm.Header().Get("ETag")}); r.Code != http.StatusOK {
		t.Fatalf("matching smtp = %d: %s", r.Code, r.Body)
	}
}

func TestIdempotencyKeyReplaysTheFirstResponse(t *testing.T) {
	h, svc := jobsHandler(t)
	key := "retry-policy-apply-0001"
	first := doHardened(h, "POST", "/api/v1/storage/policies/apply", "", map[string]string{"Idempotency-Key": key})
	if first.Code != http.StatusAccepted {
		t.Fatalf("first = %d: %s", first.Code, first.Body)
	}
	second := doHardened(h, "POST", "/api/v1/storage/policies/apply", "", map[string]string{"Idempotency-Key": key})
	if second.Code != first.Code || second.Body.String() != first.Body.String() {
		t.Fatalf("retry = %d %s, want the first result %d %s", second.Code, second.Body, first.Code, first.Body)
	}
	if second.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay header missing: %v", second.Header())
	}
	var n int
	if err := svc.DB.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("jobs after the retry = %d (%v), want 1", n, err)
	}
	conflict := doHardened(h, "POST", "/api/v1/storage/policies/apply", "{}", map[string]string{"Idempotency-Key": key})
	if conflict.Code != http.StatusConflict || problemType(t, conflict) != "idempotency-conflict" {
		t.Fatalf("same key with a different body = %d %s", conflict.Code, conflict.Body)
	}
	if short := doHardened(h, "POST", "/api/v1/storage/policies/apply", "", map[string]string{"Idempotency-Key": "x"}); short.Code != http.StatusUnprocessableEntity {
		t.Fatalf("short key = %d, want 422", short.Code)
	}
	// No key: the action runs every time, as before.
	if w := doHardened(h, "POST", "/api/v1/storage/policies/apply", "", nil); w.Code != http.StatusAccepted {
		t.Fatalf("no key = %d: %s", w.Code, w.Body)
	}
	if err := svc.DB.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("jobs after an unkeyed call = %d (%v), want 2", n, err)
	}
}
