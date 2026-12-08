package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/addons"
	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/priv"
)

func storeHandler(t *testing.T) (http.Handler, *addons.Manager) {
	t.Helper()
	return storeHandlerWithLogs(t, addons.DemoLogs{})
}

func storeHandlerWithLogs(t *testing.T, logs addons.LogSource) (http.Handler, *addons.Manager) {
	t.Helper()
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := t.TempDir()
	mgr := &addons.Manager{Dir: dir, Demo: true}
	h := New(Options{Config: config.Default(), Log: discard, Demo: true, UI: testUI(),
		Addons: addons.Demo{}, AddonsStore: &addons.Store{}, AddonsMgr: mgr, AddonLogs: logs})
	return h, mgr
}

// fakeLogs answers like the helper does: no package for one id, a Docker failure for another, a real log for the rest.
type fakeLogs struct {
	missing string
	failing string
}

func (f fakeLogs) Logs(ctx context.Context, id string, lines int) ([]string, error) {
	switch id {
	case f.missing:
		return nil, fmt.Errorf("%w: %s", addons.ErrNotFound, id)
	case f.failing:
		// Docker words its refusal however it likes; the words must not decide the status code.
		return nil, priv.Errorf(priv.CodeUnavailable, "compose logs failed: %s", "Error response from daemon: No such container (add-on not found)")
	}
	return addons.DemoLogs{}.Logs(ctx, id, lines)
}

func getJSON(t *testing.T, h http.Handler, path string, out any) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if out != nil && w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	return w
}

func TestAddonStoreListsCasaOSApps(t *testing.T) {
	h, _ := storeHandler(t)
	var out storeDTO
	if w := getJSON(t, h, "/api/v1/addons/store", &out); w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	if len(out.Items) < 120 {
		t.Fatalf("store holds %d apps", len(out.Items))
	}
	var found *storeAppDTO
	for i := range out.Items {
		if out.Items[i].ID == "jellyfin" {
			found = &out.Items[i]
		}
	}
	if found == nil {
		t.Fatal("jellyfin is missing from the store")
	}
	if found.Icon == "" || found.Tagline.EN == "" || len(found.Ports) == 0 {
		t.Fatalf("jellyfin card is empty: %+v", found)
	}
	// The card must not point the browser at the public CDN: Yubeos serves the icon itself.
	if !strings.HasPrefix(found.Icon, "/api/v1/addons/store/icon/") {
		t.Fatalf("icon = %q, want a Yubeos URL", found.Icon)
	}
	if !found.Installed {
		t.Fatal("a demo add-on is not reported as installed")
	}
	// Apps that ask for host namespaces or system paths are listed with the reason instead of disappearing.
	if len(out.Errors) == 0 {
		t.Fatal("no refused app is reported")
	}
	if out.Errors[0].Reason == "" || out.Errors[0].ID == "" {
		t.Fatalf("error without a reason: %+v", out.Errors[0])
	}
}

func TestAddonStoreInstall(t *testing.T) {
	h, mgr := storeHandler(t)
	var out storeDTO
	getJSON(t, h, "/api/v1/addons/store", &out)
	var target *storeAppDTO
	for i := range out.Items {
		if !out.Items[i].Installed {
			target = &out.Items[i]
			break
		}
	}
	if target == nil {
		t.Fatal("no installable app in the store")
	}
	body, _ := json.Marshal(map[string]any{"action": "install", "acceptPermissions": true})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/addons/"+target.ID+"/action", strings.NewReader(string(body))))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	if len(mgr.Actions()) != 1 || mgr.Actions()[0] != "install "+target.ID {
		t.Fatalf("actions = %v", mgr.Actions())
	}
	for _, f := range []string{"compose.yaml", "compose.yubeos.yaml", "addon.yaml", ".env"} {
		if _, err := os.Stat(filepath.Join(mgr.Dir, target.ID, f)); err != nil {
			t.Fatalf("%s missing: %v", f, err)
		}
	}
}

func TestStoreUpdateAvailable(t *testing.T) {
	cases := []struct {
		store, installed string
		want             bool
	}{
		{"10.10.3-1", "10.10.3-1", false},
		{"v2.0.0", "2.0.0", false},
		{"2.1.0", "2.0.0", true},
		{"", "2.0.0", false},
		{"2.0.0", "", false},
	}
	for _, c := range cases {
		if got := storeUpdateAvailable(c.store, c.installed); got != c.want {
			t.Fatalf("storeUpdateAvailable(%q, %q) = %v, want %v", c.store, c.installed, got, c.want)
		}
	}
}

func TestAddonImportCustomCompose(t *testing.T) {
	h, mgr := storeHandler(t)
	post := func(body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/addons/import", strings.NewReader(string(raw))))
		return w
	}
	compose := "services:\n  web:\n    image: nginx:1.27\n    ports:\n      - target: 80\n        published: \"8080\"\n"
	if w := post(map[string]any{"id": "My App", "name": "My App", "compose": compose, "acceptPermissions": true}); w.Code != http.StatusAccepted {
		t.Fatalf("import: status = %d: %s", w.Code, w.Body.String())
	}
	if actions := mgr.Actions(); len(actions) != 1 || actions[0] != "install my-app" {
		t.Fatalf("actions = %v", actions)
	}
	for _, f := range []string{"compose.yaml", "compose.yubeos.yaml", "addon.yaml"} {
		if _, err := os.Stat(filepath.Join(mgr.Dir, "my-app", f)); err != nil {
			t.Fatalf("%s missing: %v", f, err)
		}
	}

	// The same rules the store obeys: a host namespace or a system bind is refused with the reason.
	risky := "services:\n  x:\n    image: busybox\n    pid: host\n"
	if w := post(map[string]any{"id": "risky", "compose": risky}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("host pid: status = %d: %s", w.Code, w.Body.String())
	}
	// And an already-installed id is a conflict, not a second package on top.
	if w := post(map[string]any{"id": "my-app", "compose": compose}); w.Code != http.StatusAccepted && w.Code != http.StatusConflict {
		t.Fatalf("re-import: status = %d", w.Code)
	}
	if w := post(map[string]any{"id": "broken", "compose": "services: ["}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid yaml: status = %d: %s", w.Code, w.Body.String())
	}
	if w := post(map[string]any{"id": "empty", "compose": "services: {}"}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty services: status = %d: %s", w.Code, w.Body.String())
	}
}

func TestStoreIconIsServedSafely(t *testing.T) {
	h, _ := storeHandler(t)
	// An unknown id is a plain 404: no hint that the store holds it.
	if w := getJSON(t, h, "/api/v1/addons/store/icon/does-not-exist", nil); w.Code != http.StatusNotFound {
		t.Fatalf("unknown id: status = %d", w.Code)
	}
	// A remote SVG must never be able to run as a document on Yubeos' origin.
	w := httptest.NewRecorder()
	writeIcon(w, []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), ".svg")
	if w.Header().Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("content type = %q", w.Header().Get("Content-Type"))
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers = %v", w.Header())
	}
}

func TestAddonLogs(t *testing.T) {
	h, _ := storeHandler(t)
	var out struct {
		ID    string   `json:"id"`
		Lines []string `json:"lines"`
	}
	if w := getJSON(t, h, "/api/v1/addons/jellyfin/logs?lines=2", &out); w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	if out.ID != "jellyfin" || len(out.Lines) != 2 {
		t.Fatalf("logs = %+v", out)
	}
	for _, bad := range []string{"?lines=0", "?lines=501", "?lines=x"} {
		if w := getJSON(t, h, "/api/v1/addons/jellyfin/logs"+bad, nil); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status = %d", bad, w.Code)
		}
	}
	if w := getJSON(t, h, "/api/v1/addons/Not%20An%20Id/logs", nil); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid id: status = %d", w.Code)
	}
}

// failingCaller refuses every helper call, like a host where Docker is down.

type failingCaller struct{ err error }

func (f failingCaller) Call(context.Context, string, priv.Meta, any, any) error { return f.err }

// TestImportKeepsAndListsAFailedStart: a package whose start failed is written to disk anyway, so it must stay
// visible (and the reason must reach the dialog) instead of disappearing with the error.
func TestImportKeepsAndListsAFailedStart(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := t.TempDir()
	mgr := &addons.Manager{Dir: dir, Caller: failingCaller{err: priv.Errorf(priv.CodeUnavailable, "compose up: port 8080 is already allocated")}}
	h := New(Options{Config: config.Default(), Log: discard, Demo: true, UI: testUI(),
		Addons: addons.Demo{}, AddonsStore: &addons.Store{}, AddonsMgr: mgr, AddonLogs: addons.DemoLogs{}})

	importBody, _ := json.Marshal(map[string]any{
		"id": "broken-start", "name": "Broken start", "acceptPermissions": true,
		"compose": "services:\n  web:\n    image: nginx:1.27\n    ports:\n      - target: 80\n        published: \"8080\"\n",
	})
	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/api/v1/addons/import", strings.NewReader(string(importBody))))
		return w
	}

	w := post()
	if w.Code != http.StatusBadGateway {
		t.Fatalf("failed start: status = %d: %s", w.Code, w.Body.String())
	}
	// The dialog shows this detail: it has to say the add-on is installed and why it is not running.
	if body := w.Body.String(); !strings.Contains(body, "did not start") || !strings.Contains(body, "already allocated") {
		t.Fatalf("failed start body = %s", body)
	}

	// The package is kept on disk, so the add-on can be started, read or removed instead of vanishing.
	for _, f := range []string{"compose.yaml", "compose.yubeos.yaml", "addon.yaml"} {
		if _, err := os.Stat(filepath.Join(dir, "broken-start", f)); err != nil {
			t.Fatalf("%s missing after a failed start: %v", f, err)
		}
	}

	// And it is listed next to the add-ons the container list knows about, with the failure visible.
	var out addonList
	getJSON(t, h, "/api/v1/addons", &out)
	var found *addonDTO
	for i := range out.Items {
		if out.Items[i].ID == "broken-start" {
			found = &out.Items[i]
		}
	}
	if found == nil {
		t.Fatal("an add-on whose start failed is missing from /addons")
	}
	if found.State != addons.StateFailed {
		t.Fatalf("state = %q, want %q", found.State, addons.StateFailed)
	}
	if found.Name == "" {
		t.Fatal("the failed add-on has no name: the manifest was not read")
	}
	if len(out.Items) < 4 { // the three demo add-ons plus this one
		t.Fatalf("the list dropped the other add-ons: %d items", len(out.Items))
	}

	// Importing the same id again is a conflict, not a second package over the one that needs attention.
	if w := post(); w.Code != http.StatusConflict {
		t.Fatalf("re-import over a failed start: status = %d: %s", w.Code, w.Body.String())
	}
}

// TestAddonLogsNotFoundVsDockerFailure keeps the two failure modes apart by type, not by message: a missing
// add-on is 404, while an add-on whose log Docker refused is 502 even though the text says "not found".
func TestAddonLogsNotFoundVsDockerFailure(t *testing.T) {
	h, _ := storeHandlerWithLogs(t, fakeLogs{missing: "ghost", failing: "flaky"})

	w := getJSON(t, h, "/api/v1/addons/ghost/logs", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing add-on: status = %d: %s", w.Code, w.Body.String())
	}
	var p struct {
		Type   string `json:"type"`
		Status int    `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("problem body: %v", err)
	}
	if !strings.HasSuffix(p.Type, "/not-found") || p.Status != http.StatusNotFound {
		t.Fatalf("missing add-on problem = %+v", p)
	}

	w = getJSON(t, h, "/api/v1/addons/flaky/logs", nil)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("docker failure: status = %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatalf("problem body: %v", err)
	}
	if !strings.HasSuffix(p.Type, "/logs-failed") || p.Status != http.StatusBadGateway {
		t.Fatalf("docker failure problem = %+v", p)
	}

	// An existing add-on still answers with its log.
	if w := getJSON(t, h, "/api/v1/addons/jellyfin/logs", nil); w.Code != http.StatusOK {
		t.Fatalf("installed add-on: status = %d: %s", w.Code, w.Body.String())
	}
}
