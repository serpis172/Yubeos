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
func fakeUseradd(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "useradd.log")
	script := "#!/bin/sh\n{ echo \"ARGS: $*\"; cat; } >> '" + log + "'\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "useradd"), []byte(script), 0o755); err != nil {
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

func TestCreateReportsUseraddFailures(t *testing.T) {
	fakeUseradd(t, "echo 'useradd: group yubeos-user does not exist' >&2; exit 1")
	_, err := Create(context.Background(), "dave", Options{HomeBase: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v, want useradd's message", err)
	}
}
