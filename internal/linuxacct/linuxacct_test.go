package linuxacct

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeUseradd puts a useradd in PATH that records its arguments and then runs body.
func fakeUseradd(t *testing.T, body string) string { return fakeTool(t, "useradd", body) }

// fakeTool puts an executable in PATH that appends its arguments to a log and then runs body.
func fakeTool(t *testing.T, name, body string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, name+".log")
	script := "#!/bin/sh\n{ echo \"ARGS: $*\"; cat; } >> '" + log + "'\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// accountFor is what the passwd database answers for an account created by the fake useradd: the uid/gid of the test
// process, so the home directory can be chowned.
func accountFor(name, home string) Lookup {
	return func(want string) (Account, bool) {
		if want != name {
			return Account{}, false
		}
		return Account{Name: name, UID: os.Geteuid(), GID: os.Getegid(), Home: home}, true
	}
}

// Both entry points used to build the account themselves and drifted (one home under /var/lib, one under /home; one
// joined the Yubeos group, one did not). Create fixes the argv, so the two cannot disagree again.
func TestCreateUsesTheSameArgsAndHomeEverywhere(t *testing.T) {
	base := t.TempDir()
	name := "alice"
	home := filepath.Join(base, name)
	created := filepath.Join(t.TempDir(), "created")
	log := fakeUseradd(t, "touch '"+created+"'")
	lookup := func(want string) (Account, bool) {
		if _, err := os.Stat(created); err != nil {
			return Account{}, false
		}
		return accountFor(name, home)(want)
	}
	acct, err := Create(context.Background(), name, Options{Groups: []string{"yubeos-admin"}, HomeBase: base, Lookup: lookup})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	args, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(args))
	for _, want := range []string{"--no-create-home", "--user-group", "--home-dir " + home, "--shell /bin/bash",
		"--groups yubeos-admin", "alice"} {
		if !strings.Contains(line, want) {
			t.Fatalf("argv %q missing %q", line, want)
		}
	}
	if acct.Home != home || acct.Name != name || !acct.Created {
		t.Fatalf("account = %+v", acct)
	}
	if st, err := os.Stat(home); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("home = %v %v, want 0700", st, err)
	}
	if st, err := os.Stat(base); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("base = %v %v, want 0755", st, err)
	}
}

// The account this package created earlier is reused: the case of a Linux account whose Yubeos row could not be
// saved, where the administrator simply submits the form again.
func TestCreateReusesItsOwnAccountWithoutRunningUseradd(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "bob")
	log := fakeUseradd(t, "exit 0")
	acct, err := Create(context.Background(), "bob", Options{HomeBase: base, Lookup: accountFor("bob", home)})
	if err != nil {
		t.Fatalf("re-create: %v", err)
	}
	if acct.Created {
		t.Fatal("an existing account was reported as created")
	}
	if b, err := os.ReadFile(log); err == nil && len(b) > 0 {
		t.Fatalf("useradd ran for an existing account: %s", b)
	}
	// A home the interrupted attempt did not reach yet is created now.
	if st, err := os.Stat(home); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("home after re-create = %v %v", st, err)
	}
}

// An account somebody else made keeps its identity: the page must map it, not adopt it silently.
func TestCreateRefusesAnAccountItDidNotMake(t *testing.T) {
	base := t.TempDir()
	log := fakeUseradd(t, "exit 0")
	_, err := Create(context.Background(), "carol", Options{HomeBase: base, Lookup: accountFor("carol", "/home/carol")})
	if !errors.Is(err, ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	if b, err := os.ReadFile(log); err == nil && len(b) > 0 {
		t.Fatalf("useradd ran for an existing account: %s", b)
	}
}

func TestCreateRefusesNamesUseraddCannotTake(t *testing.T) {
	log := fakeUseradd(t, "exit 0")
	for _, name := range []string{"", "Alice", "-x", "../etc", "root:x", strings.Repeat("x", 33)} {
		if _, err := Create(context.Background(), name, Options{HomeBase: t.TempDir()}); !errors.Is(err, ErrInvalidName) {
			t.Errorf("%q = %v, want ErrInvalidName", name, err)
		}
	}
	if b, err := os.ReadFile(log); err == nil && len(b) > 0 {
		t.Fatalf("useradd ran for a refused name: %s", b)
	}
}

// A promotion moves the account from the ordinary group to the administrator group and keeps every group that is not
// one of the two Yubeos ones.
func TestSetRoleMovesTheAccountBetweenTheYubeosGroups(t *testing.T) {
	base := t.TempDir()
	acct := Account{Name: "alice", UID: os.Geteuid(), GID: os.Getegid(), Home: filepath.Join(base, "alice"),
		Groups: []string{"video", "yubeos-user"}, PrimaryGroup: "alice"}
	lookup := func(string) (Account, bool) { return acct, true }
	log := fakeTool(t, "usermod", "exit 0")
	if err := SetRole(context.Background(), "alice", true, Options{AdminGroup: "yubeos-admin", UserGroup: "yubeos-user", Lookup: lookup}); err != nil {
		t.Fatalf("set role: %v", err)
	}
	args, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	// No -a: the list replaces the supplementary groups, so the old Yubeos group goes and nothing else does.
	want := "ARGS: --groups video,yubeos-admin alice"
	if got := strings.TrimSpace(string(args)); got != want {
		t.Fatalf("usermod args = %q, want %q", got, want)
	}

	// Already in the right group: nothing runs.
	acct.Groups = []string{"video", "yubeos-admin"}
	if err := SetRole(context.Background(), "alice", true, Options{AdminGroup: "yubeos-admin", UserGroup: "yubeos-user", Lookup: lookup}); err != nil {
		t.Fatalf("no-op: %v", err)
	}
	if b, err := os.ReadFile(log); err == nil && strings.Count(string(b), "ARGS:") != 1 {
		t.Fatalf("usermod ran for an account already in the group: %s", b)
	}

	// An account whose primary group is the target needs no supplementary entry.
	acct.Groups, acct.PrimaryGroup = nil, "yubeos-admin"
	if err := SetRole(context.Background(), "alice", true, Options{AdminGroup: "yubeos-admin", UserGroup: "yubeos-user", Lookup: lookup}); err != nil {
		t.Fatalf("primary group: %v", err)
	}
}

// A supplementary group id the machine cannot resolve is not silently dropped: `usermod --groups` replaces the whole
// list, so running it would remove a membership nobody asked to remove. The change fails and says which id.
func TestSetRoleRefusesToDropAnUnresolvedGroup(t *testing.T) {
	base := t.TempDir()
	acct := Account{Name: "alice", UID: os.Geteuid(), GID: os.Getegid(), Home: filepath.Join(base, "alice"),
		Groups: []string{"yubeos-user"}, PrimaryGroup: "alice", UnresolvedGroups: []string{"4242"}}
	lookup := func(string) (Account, bool) { return acct, true }
	log := fakeTool(t, "usermod", "exit 0")
	err := SetRole(context.Background(), "alice", true, Options{AdminGroup: "yubeos-admin", UserGroup: "yubeos-user", Lookup: lookup})
	if !errors.Is(err, ErrUnknownGroup) || !strings.Contains(err.Error(), "4242") {
		t.Fatalf("err = %v, want ErrUnknownGroup naming the gid", err)
	}
	if b, err := os.ReadFile(log); err == nil && len(b) > 0 {
		t.Fatalf("usermod ran and would have dropped the unresolved group: %s", b)
	}
}

func TestSetRoleRefusesUnknownAccountsAndReportsUsermod(t *testing.T) {
	base := t.TempDir()
	if err := SetRole(context.Background(), "nobody-here", true, Options{AdminGroup: "yubeos-admin", UserGroup: "yubeos-user",
		Lookup: func(string) (Account, bool) { return Account{}, false }}); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("unknown account = %v, want ErrNoAccount", err)
	}
	fakeTool(t, "usermod", "echo 'usermod: user alice is currently used by process 1' >&2; exit 8")
	err := SetRole(context.Background(), "alice", true, Options{AdminGroup: "yubeos-admin", UserGroup: "yubeos-user",
		Lookup: func(string) (Account, bool) { return Account{Name: "alice", Home: filepath.Join(base, "alice")}, true }})
	if err == nil || !strings.Contains(err.Error(), "currently used") {
		t.Fatalf("usermod failure = %v, want its message", err)
	}
}

// Removing is limited to the accounts this package created: a home somewhere else is somebody else's account.
func TestRemoveDeletesOnlyManagedAccounts(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "alice")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	log := fakeTool(t, "userdel", "exit 0")
	lookup := func(string) (Account, bool) { return Account{Name: "alice", Home: home}, true }
	if err := Remove(context.Background(), "alice", Options{HomeBase: base, Lookup: lookup}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	args, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(args)); got != "ARGS: alice" {
		t.Fatalf("userdel args = %q", got)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("home still there: %v", err)
	}

	foreign := func(string) (Account, bool) { return Account{Name: "bob", Home: "/home/bob"}, true }
	if err := Remove(context.Background(), "bob", Options{HomeBase: base, Lookup: foreign}); !errors.Is(err, ErrNotManaged) {
		t.Fatalf("foreign home = %v, want ErrNotManaged", err)
	}
	if err := Remove(context.Background(), "carol", Options{HomeBase: base, Lookup: func(string) (Account, bool) { return Account{}, false }}); !errors.Is(err, ErrNoAccount) {
		t.Fatalf("missing account = %v, want ErrNoAccount", err)
	}
	if b, err := os.ReadFile(log); err == nil && strings.Count(string(b), "ARGS:") != 1 {
		t.Fatalf("userdel ran for an account it must not touch: %s", b)
	}
}

func TestListNamesTheManagedAccounts(t *testing.T) {
	base := t.TempDir()
	for _, d := range []string{"carol", "alice"} {
		if err := os.Mkdir(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(base, "Bad Name"), 0o700); err != nil {
		t.Fatal(err)
	}
	names, err := List(base)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "alice,carol" {
		t.Fatalf("list = %v", names)
	}
	if names, err := List(filepath.Join(base, "absent")); err != nil || len(names) != 0 {
		t.Fatalf("absent base = %v %v", names, err)
	}
}

func TestCreateReportsUseraddFailures(t *testing.T) {
	fakeUseradd(t, "echo 'useradd: group yubeos-user does not exist' >&2; exit 1")
	_, err := Create(context.Background(), "dave", Options{HomeBase: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v, want useradd's message", err)
	}
}
