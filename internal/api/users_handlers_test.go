package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/identity"
)

// fakeLinuxUsers stands in for yubeos-userd: it records what the page asked for and answers with a fixed error.
type fakeLinuxUsers struct {
	calls []string
	admin []bool
	err   error
}

func (f *fakeLinuxUsers) Create(_ context.Context, user string, admin bool) error {
	f.calls = append(f.calls, user)
	f.admin = append(f.admin, admin)
	return f.err
}

// failingStore fails the next PutAccount, to reach the one state that spans two writes: the Linux account exists and
// the Yubeos row does not.
type failingStore struct {
	identity.AccountStore
	fail int
}

func (f *failingStore) PutAccount(ctx context.Context, a identity.Account) (identity.Account, error) {
	if f.fail > 0 {
		f.fail--
		return identity.Account{}, errors.New("disk I/O error")
	}
	return f.AccountStore.PutAccount(ctx, a)
}

// The Access page can create the Linux account the terminal and SMB need, in the same step that creates the Yubeos
// account (POST) or later for an account that has none (PATCH); a refusal from the account service leaves no row behind.
func TestCreateLinuxAccountFromTheAccessPage(t *testing.T) {
	ctx := context.Background()
	database, err := db.Open(ctx, filepath.Join(t.TempDir(), "yubeos.db"), db.Migrations(), quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	store := identity.SQLStore{DB: database.DB}
	linux := &fakeLinuxUsers{}
	s := &Server{opts: Options{Accounts: store, LinuxUsers: linux, Log: quietLogger()}}

	call := func(method, target string, body any, username string) *httptest.ResponseRecorder {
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
		r = r.WithContext(context.WithValue(r.Context(), keyPrincipal, Principal{Username: "owner", Role: RoleAdmin}))
		if username != "" {
			r.SetPathValue("username", username)
		}
		w := httptest.NewRecorder()
		if method == http.MethodPost {
			s.usersCreate(w, r)
		} else {
			s.usersUpdate(w, r)
		}
		return w
	}

	// Create the Yubeos account and its Linux account together. The mapping is stored, and the form's name is the one
	// the account service was given.
	w := call(http.MethodPost, "/api/v1/users", map[string]any{"username": "mario", "password": "mario-long-password", "createLinux": true}, "")
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created accountView
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.LinuxUser != "mario" {
		t.Fatalf("created = %+v, want linuxUser mario", created)
	}
	if len(linux.calls) != 1 || linux.calls[0] != "mario" || linux.admin[0] {
		t.Fatalf("account service calls = %v admin=%v", linux.calls, linux.admin)
	}

	// A Yubeos name with a dot cannot be a Linux account name: refused before the service is asked.
	if w := call(http.MethodPost, "/api/v1/users", map[string]any{"username": "don.key", "password": "donkey-long-password", "createLinux": true}, ""); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("dotted name: %d %s", w.Code, w.Body)
	}
	if len(linux.calls) != 1 {
		t.Fatalf("the account service was asked for a name useradd cannot take: %v", linux.calls)
	}

	// Naming an existing account and asking for a new one at the same time is refused before anything runs.
	if w := call(http.MethodPost, "/api/v1/users", map[string]any{"username": "luigi", "password": "luigi-long-password",
		"linuxUser": "mario", "createLinux": true}, ""); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("both: %d %s", w.Code, w.Body)
	}

	// The role travels with the request: an administrator's Linux account joins the administrator group.
	if w := call(http.MethodPost, "/api/v1/users", map[string]any{"username": "toad", "role": "admin", "password": "toad-long-password", "createLinux": true}, ""); w.Code != http.StatusCreated {
		t.Fatalf("admin: %d %s", w.Code, w.Body)
	}
	if last := len(linux.admin) - 1; last < 0 || !linux.admin[last] {
		t.Fatalf("an administrator's account was not created as one: %v", linux.admin)
	}

	// An account that exists only in Yubeos gets one later; asking again is a conflict, not a second creation.
	if _, err := store.PutAccount(ctx, identity.Account{Username: "peach", Role: identity.User, Enabled: true, Source: identity.SourceYubeos}); err != nil {
		t.Fatal(err)
	}
	if w := call(http.MethodPatch, "/api/v1/users/peach", map[string]any{"createLinux": true}, "peach"); w.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", w.Code, w.Body)
	}
	if acct, _, _ := store.Account(ctx, "peach"); acct.LinuxUser != "peach" {
		t.Fatalf("after patch = %+v", acct)
	}
	if w := call(http.MethodPatch, "/api/v1/users/peach", map[string]any{"createLinux": true}, "peach"); w.Code != http.StatusConflict {
		t.Fatalf("second patch: %d %s", w.Code, w.Body)
	}

	// The Linux account is created but the row cannot be stored. The answer says exactly that instead of a bare 500,
	// nothing is stored, and submitting the form again stores the row: the account service reuses the account it
	// created, so the state is recoverable without a shell.
	s.opts.Accounts = &failingStore{AccountStore: store, fail: 1}
	w = call(http.MethodPost, "/api/v1/users", map[string]any{"username": "yoshi", "password": "yoshi-long-password", "createLinux": true}, "")
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "linux-account-orphaned") {
		t.Fatalf("save failure: %d %s", w.Code, w.Body)
	}
	if _, ok, _ := store.Account(ctx, "yoshi"); ok {
		t.Fatal("a failed save left a Yubeos account behind")
	}
	s.opts.Accounts = store
	if w := call(http.MethodPost, "/api/v1/users", map[string]any{"username": "yoshi", "password": "yoshi-long-password", "createLinux": true}, ""); w.Code != http.StatusCreated {
		t.Fatalf("retry after the failed save: %d %s", w.Code, w.Body)
	}
	if acct, ok, _ := store.Account(ctx, "yoshi"); !ok || acct.LinuxUser != "yoshi" {
		t.Fatalf("after the retry = %+v ok=%v", acct, ok)
	}

	// The service's refusal (a name useradd will not take, an account that already exists) is a form error and nothing
	// is stored for it; an unreachable service is a different answer.
	linux.err = fmt.Errorf("%w: the Linux account %q already exists", identity.ErrInvalid, "bowser")
	if w := call(http.MethodPost, "/api/v1/users", map[string]any{"username": "bowser", "password": "bowser-long-password", "createLinux": true}, ""); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}
	if _, ok, _ := store.Account(ctx, "bowser"); ok {
		t.Fatal("a refused Linux account left a Yubeos account behind")
	}
	linux.err = errors.New("account service is not reachable")
	if w := call(http.MethodPost, "/api/v1/users", map[string]any{"username": "daisy", "password": "daisy-long-password", "createLinux": true}, ""); w.Code != http.StatusBadGateway {
		t.Fatalf("unreachable: %d %s", w.Code, w.Body)
	}

	// A daemon without the account service answers 503 instead of pretending.
	s.opts.LinuxUsers = nil
	if w := call(http.MethodPost, "/api/v1/users", map[string]any{"username": "rosalina", "password": "rosalina-long-pw", "createLinux": true}, ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no service: %d %s", w.Code, w.Body)
	}
}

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
