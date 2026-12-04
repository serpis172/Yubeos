package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/files"
)

// ROADMAP Item 7 stage 1 at the handler layer: the authenticated principal decides which roots exist for the caller.
func TestFileHandlersFilterRootsPerPrincipal(t *testing.T) {
	base := t.TempDir()
	aliceDir, bobDir := filepath.Join(base, "alice"), filepath.Join(base, "bob")
	for _, d := range []string{aliceDir, bobDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(aliceDir, "notes.txt"), []byte("alice"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := files.NewSpecs([]files.Spec{
		{Path: aliceDir, Label: "Alice", Groups: []string{"media"}},
		{Path: bobDir, Label: "Bob", Groups: []string{"backup"}, ReadOnly: true},
	}, false).WithGroupLookup(func(user string) ([]string, error) {
		return map[string][]string{"alice": {"media"}, "bob": {"backup"}}[user], nil
	})
	s := &Server{opts: Options{Files: svc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}

	as := func(user string, role Role, method, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r = r.WithContext(context.WithValue(r.Context(), keyPrincipal, Principal{Username: user, Role: role, LinuxUser: user}))
		w := httptest.NewRecorder()
		switch {
		case strings.HasPrefix(target, "/api/v1/files/roots"):
			s.filesRoots(w, r)
		case strings.HasPrefix(target, "/api/v1/files/list"):
			s.filesList(w, r)
		case method == http.MethodPut:
			s.filesUpload(w, r)
		default:
			t.Fatalf("unrouted %s %s", method, target)
		}
		return w
	}

	rootIDs := func(user string) string {
		w := as(user, RoleUser, http.MethodGet, "/api/v1/files/roots")
		if w.Code != http.StatusOK {
			t.Fatalf("roots as %s: %d %s", user, w.Code, w.Body)
		}
		var body struct{ Roots []files.Root }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(body.Roots))
		for _, r := range body.Roots {
			ids = append(ids, r.ID)
		}
		return strings.Join(ids, ",")
	}
	if got := rootIDs("alice"); got != "r1" {
		t.Fatalf("alice sees %q, want r1", got)
	}
	if got := rootIDs("bob"); got != "r2" {
		t.Fatalf("bob sees %q, want r2", got)
	}

	if w := as("alice", RoleUser, http.MethodGet, "/api/v1/files/list?root=r2&path=."); w.Code != http.StatusNotFound {
		t.Fatalf("alice listed bob's root: %d %s", w.Code, w.Body)
	}
	if w := as("bob", RoleUser, http.MethodGet, "/api/v1/files/list?root=r2&path=."); w.Code != http.StatusOK {
		t.Fatalf("bob could not list his own root: %d %s", w.Code, w.Body)
	}
	if w := as("alice", RoleUser, http.MethodPut, "/api/v1/files/upload?root=r2&path=.&name=x"); w.Code != http.StatusNotFound {
		t.Fatalf("alice uploaded into bob's root: %d %s", w.Code, w.Body)
	}
	if w := as("bob", RoleUser, http.MethodPut, "/api/v1/files/upload?root=r2&path=.&name=x"); w.Code != http.StatusForbidden ||
		problemType(t, w) != "root-read-only" {
		t.Fatalf("read-only root accepted a write: %d %s", w.Code, w.Body)
	}
}

// The administrator role is the machine owner: it sees every root from the handler layer too, whatever its groups.
func TestFileHandlersGiveAdminEveryRoot(t *testing.T) {
	base := t.TempDir()
	a, b := filepath.Join(base, "a"), filepath.Join(base, "b")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	svc := files.NewSpecs([]files.Spec{
		{Path: a, Groups: []string{"media"}},
		{Path: b, Groups: []string{"missing-group"}},
	}, false).WithGroupLookup(func(string) ([]string, error) { return nil, nil })
	s := &Server{opts: Options{Files: svc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/files/roots", nil)
	r = r.WithContext(context.WithValue(r.Context(), keyPrincipal, Principal{Username: "owner", Role: RoleAdmin}))
	w := httptest.NewRecorder()
	s.filesRoots(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("roots as admin: %d %s", w.Code, w.Body)
	}
	var body struct{ Roots []files.Root }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Roots) != 2 {
		t.Fatalf("admin sees %d roots, want 2: %s", len(body.Roots), w.Body)
	}
}

// A token never does more than its scopes: reading is open to any token, changing something needs admin or the route's
// own scope (closes TD-021 for `read` and `files`).
func TestTokenScopesLimitMutations(t *testing.T) {
	cases := []struct {
		name       string
		scopes     []string
		method     string
		routeScope string
		want       bool
	}{
		{"read can read", []string{"read"}, http.MethodGet, "", true},
		{"read can read files", []string{"read"}, http.MethodGet, "files", true},
		{"read cannot write files", []string{"read"}, http.MethodPut, "files", false},
		{"read cannot delete", []string{"read"}, http.MethodDelete, "", false},
		{"files can write files", []string{"files"}, http.MethodPut, "files", true},
		{"files cannot write elsewhere", []string{"files"}, http.MethodPost, "", false},
		{"admin can write", []string{"admin"}, http.MethodPost, "", true},
		{"files+read can archive", []string{"read", "files"}, http.MethodPost, "files", true},
	}
	for _, c := range cases {
		if got := tokenAllows(c.scopes, c.method, c.routeScope); got != c.want {
			t.Fatalf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
