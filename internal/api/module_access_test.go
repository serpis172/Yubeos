package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/serpis172/Yubeos/internal/access"
	"github.com/serpis172/Yubeos/internal/db"
)

func TestModuleForPath(t *testing.T) {
	cases := map[string]string{
		"/api/v1/files/list":         "files",
		"/api/v1/storage/pools":      "disks",
		"/api/v1/shares":             "sharing",
		"/api/v1/terminal/sessions":  "terminal",
		"/ws/terminal/abc":           "terminal",
		"/api/v1/vms/host":           "vms",
		"/api/v1/addons/catalog":     "addons",
		"/api/v1/repopapers/library": "repopapers",
		"/api/v1/security/lockdown":  "security",
		"/api/v1/access/rules":       "access",
		"/api/v1/metrics/snapshot":   "dashboard",
		"/api/v1/auth/me":            "",
		"/api/v1/me/preferences":     "",
		"/api/v1/system/info":        "",
		"/healthz":                   "",
	}
	for path, want := range cases {
		if got := moduleForPath(path); got != want {
			t.Fatalf("moduleForPath(%q) = %q, want %q", path, got, want)
		}
	}
}

// A panel an administrator switched off answers 403 from the middleware, while the routes the shell needs stay open.
func TestModuleGateRefusesDeniedPanel(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	pol := &access.Policy{Store: &access.Store{DB: database.DB}}
	if _, err := pol.Store.CreateGroup(ctx, "amici", ""); err != nil {
		t.Fatal(err)
	}
	if err := pol.Store.AddMember(ctx, "amici", "bob"); err != nil {
		t.Fatal(err)
	}
	if err := pol.Store.SetDenials(ctx, access.SubjectGroup, "amici", []string{"vms"}); err != nil {
		t.Fatal(err)
	}
	s := &Server{opts: Options{Access: pol, Log: quietLogger()}}
	bob := Principal{Username: "bob", Role: RoleUser}

	req := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		if !s.moduleAllowed(w, r, bob) {
			if w.Code != http.StatusForbidden || problemType(t, w) != "module-forbidden" {
				t.Fatalf("%s: %d %s", path, w.Code, w.Body)
			}
		}
		return w
	}
	req("/api/v1/vms")
	req("/api/v1/files/roots")
	req("/api/v1/auth/me")
	req("/api/v1/system/info")

	// The administrator role keeps every panel and sees all of them in /auth/me.
	admin := Principal{Username: "owner", Role: RoleAdmin}
	if got := s.modulesOf(ctx, admin).Allowed; len(got) != len(access.Modules) {
		t.Fatalf("admin modules = %v", got)
	}
	if got := s.modulesOf(ctx, bob).Allowed; len(got) != len(access.DefaultModules())-1 {
		t.Fatalf("bob modules = %v", got)
	}
}
