package privd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

func stubAccounts(t *testing.T) {
	t.Helper()
	old := lookupSambaAccount
	lookupSambaAccount = func(name string) (*account, error) {
		switch name {
		case "alice":
			return &account{name: name, uid: 1001}, nil
		case "root":
			return &account{name: name, uid: 0}, nil
		case "daemon":
			return &account{name: name, uid: 1}, nil
		case "nobody":
			return &account{name: name, uid: 65534}, nil
		}
		return nil, errors.New("unknown user")
	}
	t.Cleanup(func() { lookupSambaAccount = old })
}

func setPassword(user, pw string) error {
	raw, _ := json.Marshal(sambaUserInput{User: user, Password: pw})
	_, err := sambaSetPassword(context.Background(), priv.Meta{}, raw)
	return err
}

// fakeBin puts an executable in PATH that appends its arguments and stdin to a log and then runs `body`.
func fakeBin(t *testing.T, name, body string) string {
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

func TestSambaPasswordIsRefusedForTheWrongAccountsAndPasswords(t *testing.T) {
	stubAccounts(t)
	log := fakeBin(t, "smbpasswd", "exit 0")
	for name, c := range map[string][2]string{
		"root":           {"root", "long-enough-pw"},
		"system user":    {"daemon", "long-enough-pw"},
		"nobody":         {"nobody", "long-enough-pw"},
		"unknown":        {"mallory", "long-enough-pw"},
		"flag injection": {"-x", "long-enough-pw"},
		"path":           {"../alice", "long-enough-pw"},
		"upper case":     {"Alice", "long-enough-pw"},
		"empty":          {"", "long-enough-pw"},
		"short":          {"alice", "short"},
		"too long":       {"alice", strings.Repeat("x", 129)},
		"newline":        {"alice", "first-line\nsecond-line"},
		"nul":            {"alice", "abcdefgh\x00ijk"},
	} {
		if err := setPassword(c[0], c[1]); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("smbpasswd was run for a refused request")
	}
	// unknown JSON fields are refused too (strict decoding)
	if _, err := sambaSetPassword(context.Background(), priv.Meta{}, json.RawMessage(`{"user":"alice","password":"long-enough-pw","admin":true}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func TestSambaPasswordGoesToStdinNotTheCommandLine(t *testing.T) {
	stubAccounts(t)
	log := fakeBin(t, "smbpasswd", "exit 0")
	if err := setPassword("alice", "correct horse 9!"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	got := string(b)
	if !strings.HasPrefix(got, "ARGS: -a -s alice\n") {
		t.Fatalf("unexpected invocation:\n%s", got)
	}
	if strings.Count(got, "correct horse 9!") != 2 || strings.Contains(strings.SplitN(got, "\n", 2)[0], "correct") {
		t.Fatalf("the password must be sent twice on stdin and never as an argument:\n%s", got)
	}
}

func TestSambaPasswordFailureDoesNotEchoTheSecret(t *testing.T) {
	stubAccounts(t)
	fakeBin(t, "smbpasswd", "echo 'Failed to add entry for user alice.' >&2; exit 1")
	err := setPassword("alice", "correct horse 9!")
	if err == nil || !strings.Contains(err.Error(), "Failed to add entry") {
		t.Fatalf("want smbpasswd's message, got %v", err)
	}
	if strings.Contains(err.Error(), "correct horse") {
		t.Fatal("the error leaks the password")
	}
}

func TestSambaUserStatus(t *testing.T) {
	status := func() (bool, error) {
		raw, _ := json.Marshal(sambaUserInput{User: "alice"})
		out, err := sambaUserStatus(context.Background(), priv.Meta{}, raw)
		if err != nil {
			return false, err
		}
		return out.(map[string]bool)["exists"], nil
	}
	fakeBin(t, "pdbedit", "echo 'alice:1001:'; exit 0")
	if ok, err := status(); err != nil || !ok {
		t.Fatalf("existing entry: %v %v", ok, err)
	}
	fakeBin(t, "pdbedit", "echo 'Username not found!' >&2; exit 255")
	if ok, err := status(); err != nil || ok {
		t.Fatalf("missing entry: %v %v", ok, err)
	}
	// what the real pdbedit prints when /var/lib/samba is not writable: the database cannot be opened AND it says
	// "Username not found!" (observed with Samba 4.19). That is an error, never "no entry".
	fakeBin(t, "pdbedit", "echo 'tdbsam_open: Failed to open/create TDB passwd [/var/lib/samba/private/passdb.tdb]' >&2; echo 'Username not found!' >&2; exit 255")
	if _, err := status(); err == nil {
		t.Fatal("an unreadable password database was reported as 'no entry'")
	}
	fakeBin(t, "pdbedit", "echo 'cannot open passdb' >&2; exit 1")
	if _, err := status(); err == nil {
		t.Fatal("a pdbedit failure was reported as 'no entry'")
	}
	if _, err := sambaUserStatus(context.Background(), priv.Meta{}, json.RawMessage(`{"user":"-L"}`)); err == nil {
		t.Fatal("flag-like user accepted")
	}
}

// Real smbpasswd/pdbedit against a real account. Opt-in because it needs root and an existing ordinary account:
//
//	YUBEOS_TEST_SAMBA_USER=smbtest go test ./internal/privd -run RealSamba
func TestRealSambaAccountLifecycle(t *testing.T) {
	user := os.Getenv("YUBEOS_TEST_SAMBA_USER")
	if user == "" {
		t.Skip("set YUBEOS_TEST_SAMBA_USER to an existing ordinary account to run against real Samba")
	}
	for _, b := range []string{"smbpasswd", "pdbedit"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skipf("%s not installed", b)
		}
	}
	_ = exec.Command("smbpasswd", "-x", user).Run()
	t.Cleanup(func() { _ = exec.Command("smbpasswd", "-x", user).Run() })
	exists := func() bool {
		raw, _ := json.Marshal(sambaUserInput{User: user})
		out, err := sambaUserStatus(context.Background(), priv.Meta{}, raw)
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]bool)["exists"]
	}
	if exists() {
		t.Fatal("entry exists before the test")
	}
	if err := setPassword(user, "first-password-1"); err != nil {
		t.Fatal(err)
	}
	if !exists() {
		t.Fatal("no SMB entry after setting a password")
	}
	if err := setPassword(user, "second-password-2"); err != nil { // change, not add
		t.Fatalf("changing the password: %v", err)
	}
	// and the new password is the one Samba checks: smbclient-less proof through pdbedit's NT hash changing is
	// overkill here; the stdin protocol is covered by the fake-binary tests above.
}
