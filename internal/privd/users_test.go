package privd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/priv"
)

var testUserOptions = UserOptions{AdminGroup: "yubeos-admin", UserGroup: "yubeos-user"}

// unresolvableGID is a group id no /etc/group on a test machine lists.
const unresolvableGID = 2147483646

// stubLinuxUsers replaces the passwd lookup (tests cannot create system accounts) and points the home base at a
// temporary directory: users.create must never write the real /var/lib/yubeos-userd/homes in a test. "taken" exists
// already with a home outside the managed base; "ours" is an account this service created earlier; "alice" starts
// missing and appears once the fake useradd has created the marker file.
func stubLinuxUsers(t *testing.T, marker string) *string {
	t.Helper()
	oldLookup, oldRoot := lookupLinuxUser, homeRoot
	homeRoot = t.TempDir()
	uid, gid := os.Geteuid(), os.Getegid()
	lookupLinuxUser = func(name string) (*account, error) {
		switch name {
		case "taken":
			return &account{name: name, uid: uid, gid: gid, home: "/home/taken"}, nil
		case "ours":
			return &account{name: name, uid: uid, gid: gid, home: filepath.Join(homeRoot, name)}, nil
		case "stale":
			// The passwd entry lists a group id no group answers for: a group removed while its members kept the gid.
			return &account{name: name, uid: uid, gid: gid, home: filepath.Join(homeRoot, name), groups: []int{unresolvableGID}}, nil
		case "alice":
			if marker != "" {
				if _, err := os.Stat(marker); err == nil {
					return &account{name: name, uid: uid, gid: gid, home: filepath.Join(homeRoot, name)}, nil
				}
			}
		}
		return nil, errors.New("unknown user")
	}
	t.Cleanup(func() { lookupLinuxUser, homeRoot = oldLookup, oldRoot })
	return &homeRoot
}

func createLinux(t *testing.T, name string, admin bool) (any, error) {
	t.Helper()
	raw, err := json.Marshal(createLinuxInput{User: name, Admin: admin})
	if err != nil {
		t.Fatal(err)
	}
	return usersCreate(context.Background(), testUserOptions, raw)
}

func TestCreateLinuxAccountValidatesTheNameAndRefusesExistingOnes(t *testing.T) {
	stubLinuxUsers(t, "")
	log := fakeBin(t, "useradd", "exit 0")
	for name, user := range map[string]string{
		"root":             "root",
		"nobody":           "nobody",
		"service account":  "yubeosd",
		"prefix":           "yubeos-mario",
		"flag injection":   "-x",
		"path":             "../etc",
		"upper case":       "Alice",
		"too long":         strings.Repeat("x", 33),
		"empty":            "",
		"not created here": "taken",
	} {
		if _, err := createLinux(t, user, false); err == nil {
			t.Errorf("%s (%q) must be refused", name, user)
			continue
		} else {
			var pe *priv.Error
			if !errors.As(err, &pe) || pe.Code != priv.CodeInvalidParams {
				t.Errorf("%s (%q) = %v, want invalid-params", name, user, err)
			}
		}
	}
	if b, err := os.ReadFile(log); err == nil && len(b) > 0 {
		t.Fatalf("useradd ran for a refused request: %s", b)
	}
}

func TestCreateLinuxAccountUsesAFixedArgvAndCreatesTheHome(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "created")
	root := stubLinuxUsers(t, marker)
	log := fakeBin(t, "useradd", "touch '"+marker+"'; exit 0")
	// The administrator bit picks the Yubeos group; the group comes from the service's own flags, never from the caller.
	out, err := createLinux(t, "alice", true)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	args, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	// The home directory is managed (the unit sandbox has no writable /home) and the shell is the one the terminal
	// runs; nothing from the caller except the validated name reaches the command line.
	line := string(args)
	for _, want := range []string{"--no-create-home", "--user-group", "--home-dir", filepath.Join(*root, "alice"),
		"--shell", "/bin/bash", "--groups yubeos-admin", "alice"} {
		if !strings.Contains(line, want) {
			t.Fatalf("argv %q missing %q", line, want)
		}
	}
	home := filepath.Join(*root, "alice")
	st, err := os.Stat(home)
	if err != nil {
		t.Fatalf("home: %v", err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("home mode = %v, want 0700", st.Mode().Perm())
	}
	if base, err := os.Stat(*root); err != nil || base.Mode().Perm() != 0o755 {
		t.Fatalf("home base must stay traversable: %v %v", base, err)
	}
	if res, ok := out.(struct {
		User string `json:"user"`
		UID  int    `json:"uid"`
		Home string `json:"home"`
	}); !ok || res.User != "alice" || res.Home != home {
		t.Fatalf("result = %#v", out)
	}
}

// Submitting the form again after a failed save must not fail on "the account already exists": the account this
// service created is picked up as it is, and only its home is healed.
func TestCreateLinuxAccountIsIdempotentForAccountsItCreated(t *testing.T) {
	root := stubLinuxUsers(t, "")
	log := fakeBin(t, "useradd", "exit 0")
	out, err := createLinux(t, "ours", false)
	if err != nil {
		t.Fatalf("re-create: %v", err)
	}
	if b, err := os.ReadFile(log); err == nil && len(b) > 0 {
		t.Fatalf("useradd ran for an account that already exists: %s", b)
	}
	if res, ok := out.(struct {
		User string `json:"user"`
		UID  int    `json:"uid"`
		Home string `json:"home"`
	}); !ok || res.Home != filepath.Join(*root, "ours") {
		t.Fatalf("result = %#v", out)
	}
}

func setRoleOf(t *testing.T, name string, admin bool) (any, error) {
	t.Helper()
	raw, err := json.Marshal(setRoleInput{User: name, Admin: admin})
	if err != nil {
		t.Fatal(err)
	}
	return usersSetRole(context.Background(), testUserOptions, raw)
}

func removeLinuxAccount(t *testing.T, name string) (any, error) {
	t.Helper()
	raw, err := json.Marshal(createLinuxInput{User: name})
	if err != nil {
		t.Fatal(err)
	}
	return usersRemove(context.Background(), testUserOptions, raw)
}

// A promotion from the page goes through the same `usermod` the console would run, and the service refuses to touch
// accounts that are not ordinary user accounts.
func TestSetRoleMovesTheMappedAccountBetweenTheYubeosGroups(t *testing.T) {
	stubLinuxUsers(t, "")
	log := fakeBin(t, "usermod", "exit 0")
	if _, err := setRoleOf(t, "ours", true); err != nil {
		t.Fatalf("set role: %v", err)
	}
	args, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(args); !strings.Contains(got, "--groups yubeos-admin") || !strings.Contains(got, "ours") {
		t.Fatalf("usermod args = %q", got)
	}
	for _, name := range []string{"root", "yubeosd", "alice", "-x"} {
		if _, err := setRoleOf(t, name, false); err == nil {
			t.Errorf("%q must be refused", name)
		}
	}
}

// A group id the service cannot name is not dropped from the account: `usermod --groups` replaces the list, so the
// promotion is refused and the reason names the id. Nothing else may run either.
func TestSetRoleRefusesToDropAGroupItCannotResolve(t *testing.T) {
	stubLinuxUsers(t, "")
	log := fakeBin(t, "usermod", "exit 0")
	_, err := setRoleOf(t, "stale", true)
	if err == nil || !strings.Contains(err.Error(), "2147483646") {
		t.Fatalf("err = %v, want the unresolved group id", err)
	}
	if b, err := os.ReadFile(log); err == nil && len(b) > 0 {
		t.Fatalf("usermod ran and would have dropped the group: %s", b)
	}
}

func TestRemoveDeletesOnlyTheAccountsThisServiceCreated(t *testing.T) {
	stubLinuxUsers(t, "")
	log := fakeBin(t, "userdel", "exit 0")
	if _, err := removeLinuxAccount(t, "ours"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if args, err := os.ReadFile(log); err != nil || !strings.Contains(string(args), "ours") {
		t.Fatalf("userdel args = %q err=%v", args, err)
	}
	for name, why := range map[string]string{"taken": "made by hand", "alice": "no such account", "root": "reserved", "-x": "invalid"} {
		if _, err := removeLinuxAccount(t, name); err == nil {
			t.Errorf("%q (%s) must be refused", name, why)
		} else {
			var pe *priv.Error
			if !errors.As(err, &pe) || pe.Code != priv.CodeInvalidParams {
				t.Errorf("%q = %v, want invalid-params", name, err)
			}
		}
	}
	if b, err := os.ReadFile(log); err == nil && strings.Count(string(b), "ARGS:") != 1 {
		t.Fatalf("userdel ran for an account it must not touch: %s", b)
	}
}

func TestCreateLinuxAccountReportsUseraddFailures(t *testing.T) {
	stubLinuxUsers(t, "")
	fakeBin(t, "useradd", "echo 'useradd: group yubeos-user does not exist' >&2; exit 1")
	if _, err := createLinux(t, "alice", false); err == nil {
		t.Fatal("a failing useradd must be reported")
	} else {
		var pe *priv.Error
		if !errors.As(err, &pe) || pe.Code != priv.CodeUnavailable || !strings.Contains(pe.Message, "does not exist") {
			t.Fatalf("err = %v, want unavailable with useradd's message", err)
		}
	}
}
