package privd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/priv"
)

// Ordinary Linux accounts created from Settings → Access (docs/modules/access.md §6). Samba authenticates a Unix
// account and the terminal runs as one, so an account that lives only in Yubeos cannot use either until it has one.
// This method is registered by yubeos-userd, a dedicated root service with its own unit and AppArmor profile: `useradd`
// has to create files in /etc (its lock and backup entries), which yubeos-priv — the process that holds credentials and
// second factors — is deliberately not allowed to do. One mutating method with a fixed argv: nothing here runs a
// caller's command (the other method the service registers is the `system.ping` liveness probe).
// homeRoot holds the home directories of the accounts created here: /home is a read-only empty tmpfs inside both unit
// sandboxes (ProtectHome=yes), so the standard base directory cannot be used. The directory itself stays traversable
// (0755), the per-user directory is 0700. A variable so tests can point it at a temporary directory.
var homeRoot = "/var/lib/yubeos-userd/homes"

// reservedUsers are names the page must never hand out: the package's own service accounts (yubeos, yubeosd,
// yubeos-priv, yubeos-userd) are matched by prefix below.
var reservedUsers = map[string]bool{"root": true, "nobody": true, "nogroup": true, "daemon": true, "bin": true, "sys": true}

// lookupLinuxUser is replaced in tests (they cannot create system accounts).
var lookupLinuxUser = lookupAccount

// RegisterUsers adds the account-creation method. Only yubeos-userd registers it.
func RegisterUsers(s *Server) {
	s.Register(Method{Name: "users.create", Class: Mutate, Handle: usersCreate})
}

type createLinuxInput struct {
	User string `json:"user"`
}

func usersCreate(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
	in, err := Decode[createLinuxInput](raw)
	if err != nil {
		return nil, err
	}
	if !linuxName.MatchString(in.User) {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid user name")
	}
	if reservedUsers[in.User] || strings.HasPrefix(in.User, "yubeos") {
		return nil, priv.Errorf(priv.CodeInvalidParams, "%q is reserved for Yubeos itself", in.User)
	}
	if _, err := lookupLinuxUser(in.User); err == nil {
		return nil, priv.Errorf(priv.CodeInvalidParams, "the Linux account %q already exists", in.User)
	}

	home := filepath.Join(homeRoot, in.User)
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	// No -m: the home directory is created below, inside the managed base. The password stays locked (`!`), so the
	// account can be entered through Yubeos (the terminal) or SMB (after its own SMB password), never at the console.
	cmd := exec.CommandContext(cctx, "useradd",
		"--no-create-home", "--user-group", "--home-dir", home, "--shell", "/bin/bash", in.User)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "useradd failed: %s", clipMessage(out.String()))
	}
	acct, err := lookupLinuxUser(in.User)
	if err != nil {
		return nil, priv.Errorf(priv.CodeInternal, "the account was created but cannot be looked up")
	}
	if err := ensureHome(home, acct.uid, acct.gid); err != nil {
		return nil, priv.Errorf(priv.CodeUnavailable, "the account exists but its home directory was not created: %v", err)
	}
	return struct {
		User string `json:"user"`
		UID  int    `json:"uid"`
		Home string `json:"home"`
	}{in.User, acct.uid, home}, nil
}

// ensureHome creates the account's home directory with the ownership it needs. The base stays 0755 (a home has to be
// reachable by the account that owns it), the user's own directory is 0700.
func ensureHome(home string, uid, gid int) error {
	if err := os.MkdirAll(homeRoot, 0o755); err != nil {
		return err
	}
	// The unit runs with UMask=0077, so MkdirAll's mode is masked; put the base back to a traversable mode.
	if err := os.Chmod(homeRoot, 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(home, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := os.Chmod(home, 0o700); err != nil {
		return err
	}
	return os.Chown(home, uid, gid)
}

// clipMessage keeps a tool's output short enough to travel in an error to the page.
func clipMessage(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		return s[:300]
	}
	return s
}
