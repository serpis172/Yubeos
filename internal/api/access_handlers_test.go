package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/serpis172/Yubeos/internal/access"
	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/files"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// The admin assigns a group and a folder to an account through the API and the File Explorer follows immediately; removing
// the last rule hands the root back to files.roots, so an installation that stops using the page is not locked out.
func TestAccessHandlersDriveFileVisibility(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	database, err := db.Open(ctx, filepath.Join(base, "yubeos.db"), db.Migrations(), quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.ExecContext(ctx, `INSERT INTO users_meta(username, uid, role, enabled, created_at) VALUES
		('owner',1000,'admin',1,0),('bob',1001,'user',1,0)`); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "media")
	for _, d := range []string{"Films", "Documents"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "Films", "a.mkv"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	pol := &access.Policy{Store: &access.Store{DB: database.DB}}
	svc := files.NewSpecs([]files.Spec{{Path: root, Label: "Media"}}, false).WithAuthorizer(pol)
	s := &Server{opts: Options{Files: svc, Access: pol, Log: quietLogger()}}

	as := func(principal Principal, method, target string, body any, params map[string]string) *httptest.ResponseRecorder {
		var buf io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			buf = bytes.NewReader(b)
		}
		r := httptest.NewRequest(method, target, buf)
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), keyPrincipal, principal))
		for k, v := range params {
			r.SetPathValue(k, v)
		}
		w := httptest.NewRecorder()
		switch {
		case method == http.MethodGet && target == "/api/v1/access":
			s.accessOverview(w, r)
		case method == http.MethodPost && target == "/api/v1/access/groups":
			s.accessCreateGroup(w, r)
		case method == http.MethodDelete && params["name"] != "" && params["user"] == "":
			s.accessDeleteGroup(w, r)
		case method == http.MethodPut && params["user"] != "":
			s.accessAddMember(w, r)
		case method == http.MethodDelete && params["user"] != "":
			s.accessRemoveMember(w, r)
		case method == http.MethodPut && target == "/api/v1/access/rules":
			s.accessSetRule(w, r)
		case method == http.MethodDelete && params["id"] != "":
			s.accessDeleteRule(w, r)
		default:
			t.Fatalf("unrouted %s %s %v", method, target, params)
		}
		return w
	}
	admin := Principal{Username: "owner", Role: RoleAdmin}

	if w := as(admin, http.MethodPost, "/api/v1/access/groups", map[string]string{"name": "famiglia"}, nil); w.Code != http.StatusCreated {
		t.Fatalf("create group: %d %s", w.Code, w.Body)
	}
	if w := as(admin, http.MethodPut, "/api/v1/access/groups/famiglia/members/bob", nil, map[string]string{"name": "famiglia", "user": "bob"}); w.Code != http.StatusNoContent {
		t.Fatalf("add member: %d %s", w.Code, w.Body)
	}
	rule := map[string]string{"root": root, "path": "Films", "subjectKind": "group", "subject": "famiglia", "level": "read"}
	w := as(admin, http.MethodPut, "/api/v1/access/rules", rule, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("set rule: %d %s", w.Code, w.Body)
	}
	var created access.Rule
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.ID == 0 || created.Level != files.LevelRead {
		t.Fatalf("created rule = %+v, %v", created, err)
	}

	// bob now sees the root only through Films, can read the film and cannot write.
	bob := files.Access{User: "bob", LinuxUser: "bob"} // the fixture's account is Linux-backed
	roots := svc.Roots(bob)
	if len(roots) != 1 || roots[0].Level != files.LevelNone {
		t.Fatalf("bob roots = %+v", roots)
	}
	res, err := svc.List(context.Background(), bob, roots[0].ID, "", 0, "", "")
	if err != nil || len(res.Entries) != 1 || res.Entries[0].Name != "Films" {
		t.Fatalf("bob root listing = %+v, %v", res, err)
	}
	if _, err := svc.Upload(context.Background(), bob, roots[0].ID, "Films", "b.mkv", bytes.NewReader([]byte("x")), false); err == nil {
		t.Fatal("bob wrote to a read-only grant")
	}

	// The page sees the account, its group and the rule.
	w = as(admin, http.MethodGet, "/api/v1/access", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("overview: %d %s", w.Code, w.Body)
	}
	var overview struct {
		Users  []access.User  `json:"users"`
		Groups []access.Group `json:"groups"`
		Rules  []access.Rule  `json:"rules"`
		Roots  []files.Root   `json:"roots"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if len(overview.Users) != 2 || len(overview.Groups) != 1 || len(overview.Rules) != 1 || len(overview.Roots) != 1 {
		t.Fatalf("overview = %s", w.Body)
	}
	if got := overview.Users[1]; got.Username != "owner" || len(got.Groups) != 0 {
		t.Fatalf("users = %+v", overview.Users)
	}
	if got := overview.Groups[0]; got.Name != "famiglia" || len(got.Members) != 1 || got.Members[0] != "bob" {
		t.Fatalf("groups = %+v", overview.Groups)
	}

	// Removing the last rule gives the root back to files.roots (no groups here: visible to everyone), so a mistake in
	// the Access page can always be undone.
	if w := as(admin, http.MethodDelete, "/api/v1/access/rules/1", nil, map[string]string{"id": "1"}); w.Code != http.StatusNoContent {
		t.Fatalf("delete rule: %d %s", w.Code, w.Body)
	}
	roots = svc.Roots(bob)
	if len(roots) != 1 || roots[0].Level != files.LevelWrite {
		t.Fatalf("after deleting the rule bob roots = %+v", roots)
	}
}

func TestAccessHandlersRejectInvalidRules(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	pol := &access.Policy{Store: &access.Store{DB: database.DB}}
	s := &Server{opts: Options{Access: pol, Log: quietLogger()}}
	r := httptest.NewRequest(http.MethodPut, "/api/v1/access/rules", bytes.NewReader([]byte(
		`{"root":"/mnt/a","path":"../etc","subjectKind":"user","subject":"bob","level":"write"}`)))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(context.WithValue(r.Context(), keyPrincipal, Principal{Username: "owner", Role: RoleAdmin}))
	w := httptest.NewRecorder()
	s.accessSetRule(w, r)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid rule: %d %s", w.Code, w.Body)
	}
}
