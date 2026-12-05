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
	"sort"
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
	// ErrNoAccount means there is no such Linux account (anymore).
	ErrNoAccount = errors.New("the Linux account does not exist")
	// ErrNotManaged means the account exists but this package did not create it, so it will not change or delete it.
	ErrNotManaged = errors.New("the Linux account was not created by Yubeos")
	// ErrUnknownGroup means one of the account's supplementary group ids cannot be resolved to a group name on this
	// machine. Rewriting the group list would drop that membership, so the change is refused instead.
	ErrUnknownGroup = errors.New("a supplementary group of the account cannot be resolved")
)

// Account is what a passwd lookup answers, plus whether this call created it. Groups are the supplementary group names
// (the primary group is not listed).
type Account struct {
	Name         string
	UID          int
	GID          int
	Home         string
	Groups       []string // supplementary group names
	PrimaryGroup string   // the group with GID above
	// UnresolvedGroups are supplementary group ids the passwd database lists but that answer no group name (a group
	// removed while its members kept the gid). SetRole refuses to run while one is present.
	UnresolvedGroups []string
	Created          bool
}

// Lookup resolves an account by name. Tests replace it through Options.
type Lookup func(name string) (Account, bool)

// Options are the per-caller choices; everything else is fixed so the two entry points cannot drift apart again.
type Options struct {
	Groups     []string // supplementary groups for Create: the Yubeos group the account's role needs
	AdminGroup string   // the two Yubeos groups SetRole keeps apart
	UserGroup  string
	HomeBase   string        // default HomeRoot; the tests point it at a temporary directory
	Lookup     Lookup        // default LookupAccount
	Timeout    time.Duration // how long the account tool may run, default 60s (SetRole: 30s)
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
	a := Account{Name: u.Username, UID: uid, GID: gid, Home: u.HomeDir}
	if g, err := user.LookupGroupId(u.Gid); err == nil {
		a.PrimaryGroup = g.Name
	}
	if ids, err := u.GroupIds(); err == nil {
		for _, id := range ids {
			if id == u.Gid {
				continue // the primary group is never in the supplementary list
			}
			g, err := user.LookupGroupId(id)
			if err != nil {
				// Kept apart from Groups: a group id with no name must not be forgotten by a later usermod.
				a.UnresolvedGroups = append(a.UnresolvedGroups, id)
				continue
			}
			a.Groups = append(a.Groups, g.Name)
		}
	}
	return a, true
}

// List names the accounts Yubeos created: the directories under base. The base is traversable (0755) on purpose, so the
// daemon can read it without a privileged call.
func List(base string) ([]string, error) {
	if base == "" {
		base = HomeRoot
	}
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && ValidName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// SetRole puts the account in the Yubeos group its role needs and takes it out of the other one, keeping every other
// supplementary group. It is what `usermod` does by hand, in the same service that owns account creation, and it only
// runs the command when the set actually changes (so a retry is free).
//
// A supplementary group id the machine cannot resolve fails the change: `usermod --groups` replaces the whole list, so
// running it would drop that membership, and nobody asked for it.
func SetRole(ctx context.Context, name string, admin bool, opts Options) error {
	if !ValidName(name) {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	lookup := opts.Lookup
	if lookup == nil {
		lookup = LookupAccount
	}
	acct, ok := lookup(name)
	if !ok {
		return fmt.Errorf("%w: %q", ErrNoAccount, name)
	}
	if len(acct.UnresolvedGroups) > 0 {
		return fmt.Errorf("%w: %q has the supplementary group id(s) %s, which this machine cannot resolve, so rewriting the group list would remove them; nothing was changed (repair /etc/group, or run usermod by hand)",
			ErrUnknownGroup, name, strings.Join(acct.UnresolvedGroups, ", "))
	}
	target := opts.UserGroup
	if admin {
		target = opts.AdminGroup
	}
	// Collect the groups to keep: everything that is not one of the two Yubeos groups, then the one the role needs.
	keep := make([]string, 0, len(acct.Groups)+1)
	hasTarget := false
	for _, g := range acct.Groups {
		if g == target {
			hasTarget = true
			keep = append(keep, g)
			continue
		}
		if g == opts.AdminGroup || g == opts.UserGroup {
			continue
		}
		keep = append(keep, g)
	}
	if !hasTarget && acct.PrimaryGroup != target {
		keep = append(keep, target)
	}
	if sameSet(keep, acct.Groups) {
		return nil
	}
	sort.Strings(keep)
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// No -a: the list replaces the supplementary groups, which is the point (the other Yubeos group must go).
	cmd := exec.CommandContext(cctx, "usermod", "--groups", strings.Join(keep, ","), name)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("usermod failed: %s", clip(out.String()))
	}
	return nil
}

// RoleAligned reports whether the account's Yubeos group membership says the same thing as the role: in the group the
// role needs and not in the other one. `usermod` is what makes the two agree, so false is the state a role change whose
// `usermod` failed leaves behind. A configuration without Yubeos group names decides nothing and answers true.
func RoleAligned(acct Account, admin bool, adminGroup, userGroup string) bool {
	want, other := userGroup, adminGroup
	if admin {
		want, other = adminGroup, userGroup
	}
	if want == "" {
		return true
	}
	has := func(group string) bool {
		if group == "" {
			return false
		}
		if acct.PrimaryGroup == group {
			return true
		}
		for _, g := range acct.Groups {
			if g == group {
				return true
			}
		}
		return false
	}
	return has(want) && !has(other)
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, s := range a {
		set[s] = true
	}
	for _, s := range b {
		if !set[s] {
			return false
		}
	}
	return true
}

// Remove deletes an account this package created and its home directory. It refuses every account whose home is not
// the managed one, so a mapping to an account somebody made by hand cannot turn into a `userdel` of that account.
func Remove(ctx context.Context, name string, opts Options) error {
	if !ValidName(name) {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	base := opts.HomeBase
	if base == "" {
		base = HomeRoot
	}
	lookup := opts.Lookup
	if lookup == nil {
		lookup = LookupAccount
	}
	acct, ok := lookup(name)
	if !ok {
		return fmt.Errorf("%w: %q", ErrNoAccount, name)
	}
	if filepath.Clean(acct.Home) != filepath.Join(base, name) {
		return fmt.Errorf("%w: %q", ErrNotManaged, name)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// No --remove: userdel -r also deletes the mail spool and can fail on it; the home is the directory checked above,
	// so it is removed here, under the managed base only.
	cmd := exec.CommandContext(cctx, "userdel", name)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("userdel failed: %s", clip(out.String()))
	}
	if err := os.RemoveAll(filepath.Join(base, name)); err != nil {
		return fmt.Errorf("the account was deleted but its home directory was not: %w", err)
	}
	return nil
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
