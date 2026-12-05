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

// stubLinuxUsers replaces the passwd lookup (tests cannot create system accounts) and points the home base at a
// temporary directory: users.create must never write the real /var/lib/yubeos-userd/homes in a test. "taken" exists
// already; "alice" starts missing and appears once the fake useradd has created the marker file.
func stubLinuxUsers(t *testing.T, marker string) *string {
	t.Helper()
	oldLookup, oldRoot := lookupLinuxUser, homeRoot
	homeRoot = t.TempDir()
	uid, gid := os.Geteuid(), os.Getegid()
	lookupLinuxUser = func(name string) (*account, error) {
		switch name {
		case "taken":
			return &account{name: name, uid: uid, gid: gid}, nil
		case "alice":
			if marker != "" {
				if _, err := os.Stat(marker); err == nil {
					return &account{name: name, uid: uid, gid: gid}, nil
				}
			}
		}
		return nil, errors.New("unknown user")
	}
	t.Cleanup(func() { lookupLinuxUser, homeRoot = oldLookup, oldRoot })
	return &homeRoot
}

func createLinux(t *testing.T, name string) (any, error) {
	t.Helper()
	raw, err := json.Marshal(createLinuxInput{User: name})
	if err != nil {
		t.Fatal(err)
	}
	return usersCreate(context.Background(), priv.Meta{}, raw)
}

func TestCreateLinuxAccountValidatesTheNameAndRefusesExistingOnes(t *testing.T) {
	stubLinuxUsers(t, "")
	log := fakeBin(t, "useradd", "exit 0")
	for name, user := range map[string]string{
		"root":            "root",
		"nobody":          "nobody",
		"service account": "yubeosd",
		"prefix":          "yubeos-mario",
		"flag injection":  "-x",
		"path":            "../etc",
		"upper case":      "Alice",
		"too long":        strings.Repeat("x", 33),
		"empty":           "",
		"already exists":  "taken",
	} {
		if _, err := createLinux(t, user); err == nil {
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
	out, err := createLinux(t, "alice")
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
		"--shell", "/bin/bash", "alice"} {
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

func TestCreateLinuxAccountReportsUseraddFailures(t *testing.T) {
	stubLinuxUsers(t, "")
	fakeBin(t, "useradd", "echo 'useradd: group alice exists' >&2; exit 1")
	if _, err := createLinux(t, "alice"); err == nil {
		t.Fatal("a failing useradd must be reported")
	} else {
		var pe *priv.Error
		if !errors.As(err, &pe) || pe.Code != priv.CodeUnavailable || !strings.Contains(pe.Message, "group alice exists") {
			t.Fatalf("err = %v, want unavailable with useradd's message", err)
		}
	}
}
