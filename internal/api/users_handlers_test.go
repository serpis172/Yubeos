package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/identity"
)

// An administrator creates, promotes, disables, resets and deletes Yubeos accounts through the API, and the guards that
// keep the installation usable (no self lock-out, always one enabled administrator) hold.
func TestUserAccountHandlers(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := identity.SQLStore{DB: database.DB}
	s := &Server{opts: Options{Accounts: store, Log: quietLogger()}}

	call := func(principal Principal, method, target string, body any, username string) *httptest.ResponseRecorder {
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
		if username != "" {
			r.SetPathValue("username", username)
		}
		w := httptest.NewRecorder()
		switch {
		case method == http.MethodGet:
			s.usersList(w, r)
		case method == http.MethodPost:
			s.usersCreate(w, r)
		case method == http.MethodPatch:
			s.usersUpdate(w, r)
		case method == http.MethodPut:
			s.usersPassword(w, r)
		case method == http.MethodDelete:
			s.usersDelete(w, r)
		}
		return w
	}
	owner := Principal{Username: "owner", Role: RoleAdmin}

	// Create: a Yubeos account with its own password.
	w := call(owner, http.MethodPost, "/api/v1/users", map[string]string{"username": "dora", "role": "user", "password": "dora-long-password"}, "")
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created accountView
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Source != identity.SourceYubeos || !created.Enabled || created.Role != identity.User {
		t.Fatalf("created = %+v", created)
	}
	acct, ok, err := store.Account(ctx, "dora")
	if err != nil || !ok || acct.PasswordHash == "" {
		t.Fatalf("stored account = %+v ok=%v err=%v", acct, ok, err)
	}
	// A weak password, a duplicate and an invalid name are refused with distinct answers.
	if w := call(owner, http.MethodPost, "/api/v1/users", map[string]string{"username": "weak", "password": "short"}, ""); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("weak password: %d %s", w.Code, w.Body)
	}
	if w := call(owner, http.MethodPost, "/api/v1/users", map[string]string{"username": "dora", "password": "another-long-password"}, ""); w.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d %s", w.Code, w.Body)
	}
	if w := call(owner, http.MethodPost, "/api/v1/users", map[string]string{"username": "Bad Name", "password": "another-long-password"}, ""); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid name: %d %s", w.Code, w.Body)
	}

	// The caller is an administrator of record too, so promoting dora does not make her the only one.
	if _, err := store.PutAccount(ctx, identity.Account{Username: "owner", Role: identity.Admin, Enabled: true, Source: identity.SourceLinux, LinuxUser: "owner"}); err != nil {
		t.Fatal(err)
	}

	// List shows it.
	w = call(owner, http.MethodGet, "/api/v1/users", nil, "")
	var list struct {
		Items []accountView `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Items) != 2 {
		t.Fatalf("list = %s err=%v", w.Body, err)
	}

	// Promote, disable, re-enable.
	admin := "admin"
	if w := call(owner, http.MethodPatch, "/api/v1/users/dora", map[string]any{"role": admin}, "dora"); w.Code != http.StatusOK {
		t.Fatalf("promote: %d %s", w.Code, w.Body)
	}
	off := false
	if w := call(owner, http.MethodPatch, "/api/v1/users/dora", map[string]any{"enabled": off}, "dora"); w.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if acct, _, _ := store.Account(ctx, "dora"); acct.Enabled || acct.Role != identity.Admin {
		t.Fatalf("after disable = %+v", acct)
	}

	// Guards: no self lock-out, and the last enabled administrator cannot be demoted or deleted.
	if w := call(owner, http.MethodPatch, "/api/v1/users/owner", map[string]any{"enabled": false}, "owner"); w.Code != http.StatusConflict {
		t.Fatalf("self disable: %d %s", w.Code, w.Body)
	}
	if w := call(owner, http.MethodDelete, "/api/v1/users/owner", nil, "owner"); w.Code != http.StatusConflict {
		t.Fatalf("self delete: %d %s", w.Code, w.Body)
	}
	// A caller whose session says administrator but who is not the enabled administrator of record cannot remove the last one.
	phantom := Principal{Username: "phantom", Role: RoleAdmin}
	if w := call(phantom, http.MethodDelete, "/api/v1/users/owner", nil, "owner"); w.Code != http.StatusConflict {
		t.Fatalf("last admin: %d %s", w.Code, w.Body)
	}
	// With two enabled administrators the demotion is allowed again.
	if w := call(owner, http.MethodPatch, "/api/v1/users/dora", map[string]any{"role": "user", "enabled": true}, "dora"); w.Code != http.StatusOK {
		t.Fatalf("demote after enabling: %d %s", w.Code, w.Body)
	}

	// Password reset replaces the hash; a Linux-backed account keeps its OS password.
	before := acct.PasswordHash
	if w := call(owner, http.MethodPut, "/api/v1/users/dora/password", map[string]string{"password": "brand-new-long-pw"}, "dora"); w.Code != http.StatusNoContent {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	if after, _, _ := store.Account(ctx, "dora"); after.PasswordHash == before {
		t.Fatal("the password hash did not change")
	}
	if w := call(owner, http.MethodPut, "/api/v1/users/owner/password", map[string]string{"password": "brand-new-long-pw"}, "owner"); w.Code != http.StatusConflict {
		t.Fatalf("os-managed password: %d %s", w.Code, w.Body)
	}

	// Delete removes the row.
	if w := call(owner, http.MethodDelete, "/api/v1/users/dora", nil, "dora"); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if _, ok, _ := store.Account(ctx, "dora"); ok {
		t.Fatal("the account survived its deletion")
	}
	if w := call(owner, http.MethodDelete, "/api/v1/users/dora", nil, "dora"); w.Code != http.StatusNotFound {
		t.Fatalf("delete missing: %d %s", w.Code, w.Body)
	}
}
