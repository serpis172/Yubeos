// Package linuxacct creates the ordinary Linux account behind a Yubeos account (docs/modules/access.md §6): Samba
// authenticates a Unix account and the terminal runs as one, so an account that lives only in Yubeos cannot use either
// until it has one. Settings → Access (through yubeos-userd) and `yubeosctl user add --linux` both call Create, so the
// account is the same whichever entry point made it: same home base, same shell, same locked password, same argv.
package linuxacct

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// HomeRoot holds the accounts created here. /home is a read-only empty tmpfs inside both unit sandboxes
// (ProtectHome=yes), in yubeos-userd and in the terminal's helper, so the standard base cannot be used. The base itself
// stays traversable (0755) so an account can reach its own directory, which is 0700.
const HomeRoot = "/var/lib/yubeos-userd/homes"

// Shell is the login shell the terminal runs; without it the account would get /bin/sh from useradd's defaults.
const Shell = "/bin/bash"

// namePattern matches what useradd accepts.
var namePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// ValidName reports whether name can be handed to useradd.
func ValidName(name string) bool { return namePattern.MatchString(name) }

var (
	// ErrInvalidName means useradd would not take the name.
	ErrInvalidName = errors.New("invalid Linux account name")
	// ErrExists means an account with that name is already on the machine and was not created here (its home is
	// outside the managed base): adopting it would silently hand a Yubeos account somebody else's identity.
	ErrExists = errors.New("the Linux account already exists")
)

// Account is what a passwd lookup answers, plus whether this call created it.
type Account struct {
	Name    string
	UID     int
	GID     int
	Home    string
	Created bool
}

// Lookup resolves an account by name. Tests replace it through Options.
type Lookup func(name string) (Account, bool)

// Options are the per-caller choices; everything else is fixed so the two entry points cannot drift apart again.
type Options struct {
	Groups   []string      // supplementary groups: the Yubeos group the account's role needs
	HomeBase string        // default HomeRoot; the tests point it at a temporary directory
	Lookup   Lookup        // default LookupAccount
	Timeout  time.Duration // how long useradd may run, default 60s
}

// Create adds the account and its home directory. Running it again for an account this package created earlier (its
// home is the managed one) is a no-op that heals the home: a Linux account whose Yubeos row could not be saved — the
// state left by a failure between the two writes — is picked up by simply submitting the form again.
//
// The password stays locked (`!`): the account is entered through Yubeos (the terminal) or SMB (after its own SMB
// password), never at the console.
func Create(ctx context.Context, name string, opts Options) (Account, error) {
	if !ValidName(name) {
		return Account{}, fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	base := opts.HomeBase
	if base == "" {
		base = HomeRoot
	}
	home := filepath.Join(base, name)
	lookup := opts.Lookup
	if lookup == nil {
		lookup = LookupAccount
	}
	if acct, ok := lookup(name); ok {
		if filepath.Clean(acct.Home) != filepath.Clean(home) {
			return Account{}, fmt.Errorf("%w: %q", ErrExists, name)
		}
		// Ours already: an interrupted earlier attempt (or the same form submitted twice). Only the home, which the
		// failed attempt may not have reached yet, can be missing.
		if err := ensureHome(base, home, acct.UID, acct.GID); err != nil {
			return Account{}, fmt.Errorf("the account exists but its home directory could not be created: %w", err)
		}
		acct.Home, acct.Name = home, name
		return acct, nil
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// No -m: the home directory is created below, inside the managed base. Nothing from the caller except the
	// validated name and the groups chosen by the caller's configuration reaches the command line.
	args := []string{"--no-create-home", "--user-group", "--home-dir", home, "--shell", Shell}
	if len(opts.Groups) > 0 {
		args = append(args, "--groups", strings.Join(opts.Groups, ","))
	}
	cmd := exec.CommandContext(cctx, "useradd", append(args, name)...)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return Account{}, fmt.Errorf("useradd failed: %s", clip(out.String()))
	}
	acct, ok := lookup(name)
	if !ok {
		return Account{}, errors.New("the account was created but cannot be looked up")
	}
	if err := ensureHome(base, home, acct.UID, acct.GID); err != nil {
		return Account{}, fmt.Errorf("the account exists but its home directory was not created: %w", err)
	}
	acct.Name, acct.Home, acct.Created = name, home, true
	return acct, nil
}

// LookupAccount resolves an account through the passwd database.
func LookupAccount(name string) (Account, bool) {
	u, err := user.Lookup(name)
	if err != nil {
		return Account{}, false
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return Account{}, false
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return Account{}, false
	}
	return Account{Name: u.Username, UID: uid, GID: gid, Home: u.HomeDir}, true
}

// ensureHome creates the account's home directory with the ownership it needs. The base stays 0755 (a home has to be
// reachable by the account that owns it), the user's own directory is 0700.
func ensureHome(base, home string, uid, gid int) error {
	if err := os.MkdirAll(base, 0o755); err != nil {
		return err
	}
	// yubeos-userd runs with UMask=0077, so MkdirAll's mode is masked; put the base back to a traversable mode.
	if err := os.Chmod(base, 0o755); err != nil {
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

// clip keeps a tool's output short enough to travel in an error to the page.
func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		return s[:300]
	}
	return s
}
