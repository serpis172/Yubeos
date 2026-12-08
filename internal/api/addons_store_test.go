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
