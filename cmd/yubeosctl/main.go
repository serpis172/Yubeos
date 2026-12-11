// Command yubeosctl is the local administration CLI: first admin / reset links, health checks, audit verification.
// It talks to yubeos-priv over the Unix socket as root (docs/AUTHENTICATION.md §9, docs/DEPLOYMENT.md).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/serpis172/Yubeos/internal/audit"
	"github.com/serpis172/Yubeos/internal/backup"
	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/linuxacct"
	"github.com/serpis172/Yubeos/internal/priv"
	"github.com/serpis172/Yubeos/internal/privd/credstore"
	"github.com/serpis172/Yubeos/internal/sysdunit"
	"github.com/serpis172/Yubeos/internal/version"
)

const usage = `yubeosctl — Yubeos administration

Usage:
  yubeosctl user add <account> [--admin] [--linux] [--ttl MIN]  Linux account: print its one-time setup link; Yubeos account: set the administrator role, or with --linux create the Linux account it lacks
  yubeosctl user reset <account> [--ttl MIN]              Linux account: disable the password and issue a reset link (Yubeos account: refused)
  yubeosctl user reset <account> --2fa                    remove TOTP, passkeys and trusted devices (sign-in then requires re-enrolment)
  yubeosctl lockdown on|off|status                        block / allow ALL remote-origin requests immediately
  yubeosctl status                                        one-screen summary: version, exposure, lockdown, helper
  yubeosctl doctor [--remote]                             check helper, configuration, Yubeos groups, file permissions (and remote-access readiness)
  yubeosctl audit verify                                  verify the audit log hash chain
  yubeosctl backup [--out FILE]                           export the daemon database + configuration (no credentials, no file data)
  yubeosctl restore <archive> [--restore-config] [--force]  validate and restore a backup (stop yubeosd first)
  yubeosctl dropin [--print|--check|--reload]             make files.roots writable for the file worker (systemd ReadWritePaths= drop-in of yubeos-priv)
  yubeosctl version

Common flags: --config PATH  --socket PATH  --state-dir PATH  --url https://host
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

type common struct {
	configPath, socket, stateDir, url string
}

func (c *common) flags(fs *flag.FlagSet) {
	fs.StringVar(&c.configPath, "config", "", "config file (default: /etc/yubeos/config.yaml if present)")
	fs.StringVar(&c.socket, "socket", "/run/yubeos/priv.sock", "helper socket")
	fs.StringVar(&c.stateDir, "state-dir", "/var/lib/yubeos", "daemon state directory")
	fs.StringVar(&c.url, "url", "", "public base URL used in the printed link (default: https://<first allowedHosts or hostname>)")
}

func (c *common) loadConfig() (config.Config, error) {
	path := c.configPath
	if path == "" {
		if _, err := os.Stat("/etc/yubeos/config.yaml"); err == nil {
			path = "/etc/yubeos/config.yaml"
		}
	}
	return config.Load(path, os.Environ())
}

func run(args []string, out, errw io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(errw, usage)
		return 2
	}
	switch args[0] {
	case "version":
		fmt.Fprintf(out, "yubeosctl %s (%s)\n", version.Version, version.Commit)
		return 0
	case "user":
		return userCmd(args[1:], out, errw)
	case "doctor":
		return doctorCmd(args[1:], out, errw)
	case "audit":
		return auditCmd(args[1:], out, errw)
	case "backup":
		return backupCmd(args[1:], out, errw)
	case "restore":
		return restoreCmd(args[1:], out, errw)
	case "dropin":
		return dropinCmd(args[1:], out, errw)
	case "lockdown":
		return lockdownCmd(args[1:], out, errw)
	case "status":
		return statusCmd(args[1:], out, errw)
	case "help", "-h", "--help":
		fmt.Fprint(out, usage)
		return 0
	}
	fmt.Fprintf(errw, "yubeosctl: unknown command %q\n\n%s", args[0], usage)
	return 2
}

func userCmd(args []string, out, errw io.Writer) int {
	if len(args) < 2 || (args[0] != "add" && args[0] != "reset") {
		fmt.Fprint(errw, usage)
		return 2
	}
	action, name := args[0], strings.ToLower(args[1])
	fs := flag.NewFlagSet("user "+action, flag.ContinueOnError)
	fs.SetOutput(errw)
	var c common
	c.flags(fs)
	admin := fs.Bool("admin", false, "expect the account to be an administrator (checks group membership)")
	ttl := fs.Int("ttl", 60, "link validity in minutes (1..1440)")
	reset2fa := fs.Bool("2fa", false, "reset: remove second factors instead of the password")
	linux := fs.Bool("linux", false, "add: create the missing Linux account (home, login shell, Yubeos group) and map it")
	if err := fs.Parse(args[2:]); err != nil {
		return 2
	}
	if *linux && action != "add" {
		fmt.Fprintln(errw, "yubeosctl: --linux is only valid with `user add`")
		return 2
	}
	if *reset2fa {
		if action != "reset" {
			fmt.Fprintln(errw, "yubeosctl: --2fa is only valid with `user reset`")
			return 2
		}
		return reset2FA(&c, name, out, errw)
	}
	// An account whose password lives in Yubeos (source "yubeos") is authoritative in the daemon database: a setup link
	// would write a credential nothing checks, and the Linux password is not the one that signs in. Resolve it before
	// anything touches the OS.
	if code, done := yubeosAccountCmd(&c, action, name, *admin, *linux, out, errw); done {
		return code
	}
	if !credstore.ValidUsername.MatchString(name) {
		fmt.Fprintf(errw, "yubeosctl: %q is not a valid Linux account name\n", name)
		return 2
	}
	cfg, err := c.loadConfig()
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1
	}
	if _, err := user.Lookup(name); err != nil {
		if !*linux {
			fmt.Fprintf(errw, "yubeosctl: no Linux account %q on this machine.\n  Create it with `sudo yubeosctl user add %s --linux` (home directory, /bin/bash, Yubeos group), or map an existing account in Settings → Access.\n", name, name)
			return 1
		}
		group := cfg.Auth.UserGroup
		if *admin {
			group = cfg.Auth.AdminGroup
		}
		acct, err := addLinuxAccount(name, group)
		if err != nil {
			fmt.Fprintln(errw, "yubeosctl:", err)
			return 1
		}
		fmt.Fprintf(out, "Created the Linux account %s (home %s, shell /bin/bash, group %s); the setup link below sets its password.\n", name, acct.Home, group)
	} else if *linux {
		fmt.Fprintf(out, "The Linux account %s already exists; nothing to create.\n", name)
	}
	info, _ := identity.Linux{AdminGroup: cfg.Auth.AdminGroup, UserGroup: cfg.Auth.UserGroup, AllowRoot: cfg.Auth.AllowRoot}.Lookup(context.Background(), name)
	switch {
	case *admin && info.Role != identity.Admin:
		fmt.Fprintf(errw, "yubeosctl: %s is not in group %q, so it would not be an administrator.\n  Fix: sudo usermod -aG %s %s   (then run this command again)\n", name, cfg.Auth.AdminGroup, cfg.Auth.AdminGroup, name)
		return 1
	case info.Role == "":
		fmt.Fprintf(errw, "warning: %s is in neither %q nor %q: it cannot sign in until you add it to one of them.\n", name, cfg.Auth.AdminGroup, cfg.Auth.UserGroup)
	}
	purpose := "first-password"
	if action == "reset" {
		purpose = "reset"
	}
	var res struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expiresAt"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := priv.NewClient(c.socket).Call(ctx, "auth.setup.create", priv.Meta{Actor: "yubeosctl"}, map[string]any{"username": name, "purpose": purpose, "ttlMinutes": *ttl}, &res); err != nil {
		if errors.Is(err, priv.ErrUnavailable) {
			fmt.Fprintf(errw, "yubeosctl: cannot reach the helper at %s — is yubeos-priv running? (and are you root: sudo yubeosctl …)\n", c.socket)
		} else {
			fmt.Fprintln(errw, "yubeosctl:", err)
		}
		return 1
	}
	base := c.url
	if base == "" {
		host := ""
		if len(cfg.Server.AllowedHosts) > 0 {
			host = cfg.Server.AllowedHosts[0]
		} else if h, err := os.Hostname(); err == nil {
			host = h
		}
		base = "https://" + host
	}
	fmt.Fprintf(out, "Setup link for %s (single use, valid until %s):\n\n  %s/setup?token=%s\n\n", name, time.UnixMilli(res.ExpiresAt).Format(time.RFC1123), strings.TrimRight(base, "/"), res.Token)
	fmt.Fprintln(out, "Open it from a computer on the LOCAL network: setup links are refused from the internet.")
	if action == "reset" {
		fmt.Fprintln(out, "The previous password no longer works and existing sessions of this user end within a minute.")
	}
	return 0
}

// yubeosAccountCmd handles `user add|reset` for an account whose password lives in Yubeos (source "yubeos"). Such an
// account has no setup link to mint and no Linux password that signs in: the only things the CLI can do are change the
// role in the daemon database, which is where the account's role, enable switch and credential live, and (with
// `--linux`) give it the Linux account the terminal and Samba run as. handled is false when the account does not exist
// or is Linux-backed, and the Linux path of `user add|reset` then applies.
func yubeosAccountCmd(c *common, action, name string, admin, addLinux bool, out, errw io.Writer) (code int, handled bool) {
	path := filepath.Join(c.stateDir, "yubeos.db")
	if _, err := os.Stat(path); err != nil {
		return 0, false // no daemon database yet: a fresh install, where the account can only be a Linux one
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ro, err := db.OpenReadOnly(ctx, path)
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1, true
	}
	acct, ok, err := identity.SQLStore{DB: ro.DB}.Account(ctx, name)
	_ = ro.Close()
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1, true
	}
	if !ok || acct.Source != identity.SourceYubeos {
		return 0, false
	}
	switch action {
	case "reset":
		fmt.Fprintf(errw, "yubeosctl: %s signs in with a password stored in Yubeos: there is no setup link to mint and no Linux password to reset.\n", name)
		fmt.Fprintln(errw, "  Reset it from Settings → Access → Yubeos accounts (that ends its sessions and trusted devices), or let the account change it in Security.")
		fmt.Fprintf(errw, "  To remove only its second factors: sudo yubeosctl user reset %s --2fa\n", name)
		return 1, true
	}
	if addLinux {
		if acct.LinuxUser != "" {
			fmt.Fprintf(out, "%s already runs as the Linux account %s: nothing to create.\n", name, acct.LinuxUser)
		} else {
			next, code := addLinuxToYubeosAccount(ctx, c, path, acct, admin, out, errw)
			if code != 0 {
				return code, true
			}
			acct = next
		}
		if !admin || acct.Role == identity.Admin {
			return 0, true
		}
	}
	if !admin {
		fmt.Fprintf(out, "%s already exists and signs in with a password stored in Yubeos: nothing to do.\n", name)
		fmt.Fprintln(out, "  The password is managed in Settings → Access → Yubeos accounts.")
		fmt.Fprintf(out, "  To make it an administrator: sudo yubeosctl user add %s --admin\n", name)
		return 0, true
	}
	if acct.Role == identity.Admin {
		fmt.Fprintf(out, "%s is already a Yubeos administrator (role stored in %s); nothing changed.\n", name, path)
		return 0, true
	}
	d, err := db.Open(ctx, path, db.Migrations(), nil)
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1, true
	}
	defer d.Close()
	acct.Role = identity.Admin
	if _, err := (identity.SQLStore{DB: d.DB}).PutAccount(ctx, acct); err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1, true
	}
	if err := auditCLI(ctx, d, "user.update", name, map[string]any{"role": string(acct.Role), "enabled": acct.Enabled, "linuxUser": acct.LinuxUser}); err != nil {
		fmt.Fprintf(errw, "yubeosctl: %s is now an administrator, but the audit entry could not be written: %v\n", name, err)
		return 1, true
	}
	// The Linux identity follows the role, exactly as it does when the same change is made in Settings → Access.
	if acct.LinuxUser != "" {
		cfg, err := c.loadConfig()
		if err != nil {
			fmt.Fprintln(errw, "yubeosctl:", err)
			return 1, true
		}
		if err := setLinuxRole(ctx, acct.LinuxUser, true, linuxacct.Options{AdminGroup: cfg.Auth.AdminGroup, UserGroup: cfg.Auth.UserGroup}); err != nil {
			fmt.Fprintf(errw, "yubeosctl: %s is now an administrator, but its Linux account %s kept the ordinary group: %v\n", name, acct.LinuxUser, err)
			fmt.Fprintf(errw, "  Retry the command, or fix it with: sudo usermod -aG %s %s\n", cfg.Auth.AdminGroup, acct.LinuxUser)
			return 1, true
		}
		fmt.Fprintf(out, "Its Linux account %s is now in group %s.\n", acct.LinuxUser, cfg.Auth.AdminGroup)
	}
	fmt.Fprintf(out, "%s is now a Yubeos administrator: the role was updated in %s.\n", name, path)
	fmt.Fprintln(out, "  Its password stays in Yubeos: manage it in Settings → Access → Yubeos accounts.")
	fmt.Fprintln(out, "  No setup link was created and no Linux password was touched.")
	return 0, true
}

// addLinuxToYubeosAccount gives an account that lives only in Yubeos the Linux account the terminal and Samba run as,
// and records the mapping. It is the console half of "manage SMB from Yubeos": afterwards the person signs in, sets an
// SMB password from the Sharing page, and a share can name the account or its group. The change lands in the audit log
// as a user.update with actor yubeosctl, next to the same change made from Settings → Access.
func addLinuxToYubeosAccount(ctx context.Context, c *common, dbPath string, acct identity.Account, admin bool, out, errw io.Writer) (identity.Account, int) {
	cfg, err := c.loadConfig()
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return acct, 1
	}
	// The Linux group is what gives the account its role until the row exists; the row already decides it here, so the
	// group only has to agree with the role the account has (or is about to get with --admin).
	group := cfg.Auth.UserGroup
	if admin || acct.Role == identity.Admin {
		group = cfg.Auth.AdminGroup
	}
	linuxAcct, err := addLinuxAccount(acct.Username, group)
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return acct, 1
	}
	d, err := db.Open(ctx, dbPath, db.Migrations(), nil)
	if err != nil {
		fmt.Fprintf(errw, "yubeosctl: the Linux account %s exists but the mapping was not saved (run the same command again to record it): %v\n", acct.Username, err)
		return acct, 1
	}
	defer d.Close()
	acct.LinuxUser = acct.Username
	updated, err := (identity.SQLStore{DB: d.DB}).PutAccount(ctx, acct)
	if err != nil {
		fmt.Fprintf(errw, "yubeosctl: the Linux account %s exists but the mapping was not saved (run the same command again to record it): %v\n", acct.Username, err)
		return acct, 1
	}
	if err := auditCLI(ctx, d, "user.update", acct.Username, map[string]any{"role": string(updated.Role), "enabled": updated.Enabled, "linuxUser": updated.LinuxUser}); err != nil {
		fmt.Fprintf(errw, "yubeosctl: the Linux account %s exists and is mapped, but the audit entry could not be written: %v\n", acct.Username, err)
		return updated, 1
	}
	fmt.Fprintf(out, "Created the Linux account %s (home %s, shell /bin/bash, group %s) and mapped it to %s.\n", acct.Username, linuxAcct.Home, group, acct.Username)
	fmt.Fprintln(out, "  It signs in here with its Yubeos password; the terminal and SMB now run as this account. Set its SMB password in Sharing.")
	return updated, 0
}

// addLinuxAccount and setLinuxRole are the two calls that change the machine's accounts. Variables so a test can check
// which group each path chooses without creating accounts on the machine; the CLI always uses linuxacct itself.
var (
	addLinuxAccount = createLinuxAccount
	setLinuxRole    = linuxacct.SetRole
	// lookupLinuxAccount resolves an account through the passwd database; doctor's group check reads through it so a
	// test can name an account without touching the machine's own.
	lookupLinuxAccount = linuxacct.LookupAccount
)

// createLinuxAccount adds the ordinary Linux account the terminal and Samba need: a home directory, a login shell and
// the group that decides the role. It runs here, as root and outside the helper's sandbox (which cannot write
// /etc/passwd), and leaves the password locked: a setup link sets it through yubeos-priv, and Samba gets its own
// password from the Sharing page. The account itself is created by internal/linuxacct, the same code yubeos-userd runs
// for Settings → Access, so both entry points produce the same account, in the same home.
func createLinuxAccount(name, group string) (linuxacct.Account, error) {
	if _, err := user.LookupGroup(group); err != nil {
		return linuxacct.Account{}, fmt.Errorf("the group %q does not exist: install the Yubeos groups first (the package ships them in sysusers.d), or create the account by hand with `sudo adduser %s` and map it in Settings → Access", group, name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	acct, err := linuxacct.Create(ctx, name, linuxacct.Options{Groups: []string{group}})
	if errors.Is(err, linuxacct.ErrExists) {
		return linuxacct.Account{}, fmt.Errorf("the Linux account %s already exists with a home directory Yubeos does not manage: map it in Settings → Access instead of creating it, so the terminal and SMB use its own home", name)
	}
	return acct, err
}

// auditCLI records a change made from the machine's console in the same hash-chained log the Access page writes to:
// otherwise the same promotion or reset would appear there when done from the page and nowhere when done by root.
// There is no request id and no address, because being root on the host is the root of trust (docs/AUTHENTICATION.md
// §9); the actor and the `via` parameter are what tell the two apart.
func auditCLI(ctx context.Context, d *db.DB, action, target string, params map[string]any) error {
	if params == nil {
		params = map[string]any{}
	}
	params["via"] = "yubeosctl"
	return audit.New(d, nil, nil).Append(ctx, audit.Entry{Actor: "yubeosctl", Role: string(identity.Admin),
		Action: action, Target: target, Result: audit.OK, Params: params})
}

type check struct{ level, name, detail string } // level: ok | warn | fail

func doctorCmd(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(errw)
	var c common
	c.flags(fs)
	remote := fs.Bool("remote", false, "also check remote-access readiness (docs/REMOTE-ACCESS.md §7)")
	credDir := fs.String("priv-state-dir", "/var/lib/yubeos-priv", "helper state directory")
	usersSock := fs.String("users-socket", "/run/yubeos-userd/users.sock", "yubeos-userd socket (Linux account creation)")
	linuxHome := fs.String("linux-home", linuxacct.HomeRoot, "home base of the Linux accounts yubeos-userd created (their groups are checked)")
	dropinDir := fs.String("dropin-dir", sysdunit.DropInDir, "systemd drop-in directory of "+sysdunit.Unit)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var checks []check
	add := func(level, name, detail string) { checks = append(checks, check{level, name, detail}) }

	cfg, err := c.loadConfig()
	if err != nil {
		add("fail", "configuration", err.Error())
	} else {
		add("ok", "configuration", fmt.Sprintf("valid (exposure=%s, tls=%s)", cfg.Server.Exposure, cfg.Server.TLS.Mode))
		for _, w := range cfg.Warnings() {
			add("warn", "configuration", w)
		}
	}

	var pong struct {
		Version string `json:"version"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := priv.NewClient(c.socket).Call(ctx, "system.ping", priv.Meta{Actor: "yubeosctl"}, nil, &pong); err != nil {
		add("fail", "helper", fmt.Sprintf("cannot reach yubeos-priv at %s (%v)", c.socket, err))
	} else {
		add("ok", "helper", "yubeos-priv "+pong.Version+" answers on "+c.socket)
	}
	// The account service is only needed by Settings → Access, so an unreachable one is a warning, not a failure: the
	// rest of Yubeos works without it.
	var upong struct {
		Version string `json:"version"`
	}
	if err := priv.NewClient(*usersSock).Call(ctx, "system.ping", priv.Meta{Actor: "yubeosctl"}, nil, &upong); err != nil {
		add("warn", "accounts", fmt.Sprintf("cannot reach yubeos-userd at %s (%v): Settings → Access cannot create Linux accounts (existing accounts and mappings still work)", *usersSock, err))
	} else {
		add("ok", "accounts", "yubeos-userd "+upong.Version+" answers on "+*usersSock)
	}

	permCheck := func(name, path string, wantMax os.FileMode) {
		st, err := os.Stat(path)
		switch {
		case err != nil:
			add("warn", name, path+": "+err.Error())
		case st.Mode().Perm()&^wantMax != 0:
			add("fail", name, fmt.Sprintf("%s has mode %o; must be %o or stricter", path, st.Mode().Perm(), wantMax))
		default:
			add("ok", name, fmt.Sprintf("%s mode %o", path, st.Mode().Perm()))
		}
	}
	permCheck("helper state dir", *credDir, 0o700)
	permCheck("credential store", filepath.Join(*credDir, "credentials.db"), 0o600)
	permCheck("pepper key", filepath.Join(*credDir, "pepper.key"), 0o600)
	permCheck("daemon database", filepath.Join(c.stateDir, "yubeos.db"), 0o600)
	if latest, err := db.LatestMigration(db.Migrations()); err != nil {
		add("warn", "schema", "cannot read the migration list: "+err.Error())
	} else {
		checks = append(checks, schemaCheck(context.Background(), filepath.Join(c.stateDir, "yubeos.db"), latest))
	}

	if err == nil {
		// yubeos-userd reads the same auth.adminGroup/userGroup from this configuration: if either group is missing on
		// the machine, creating a Linux account from Settings → Access fails with the service's own error.
		missing := []string{}
		for _, g := range []string{cfg.Auth.AdminGroup, cfg.Auth.UserGroup} {
			if !linuxGroupExists(g) {
				missing = append(missing, g)
			}
		}
		switch len(missing) {
		case 0:
			add("ok", "groups", fmt.Sprintf("%s and %s exist (yubeos-userd creates accounts in them)", cfg.Auth.AdminGroup, cfg.Auth.UserGroup))
		default:
			add("fail", "groups", fmt.Sprintf("the Yubeos group(s) %s do not exist on this machine: creating a Linux account from Settings → Access would fail; create them or fix auth.adminGroup/userGroup", quoteList(missing)))
		}
		// A stale supplementary group id blocks a role change (SetRole refuses to rewrite the list without it), and a
		// role change whose `usermod` failed leaves the row and the Linux group disagreeing: name both here, for the
		// accounts under the managed base and for the ones the database maps (a mapping may name an account whose home
		// is elsewhere, which the base does not contain), before the administrator hits them.
		daemonDB := filepath.Join(c.stateDir, "yubeos.db")
		accounts, listErr := linuxacct.List(*linuxHome)
		mapped, mappedErr := mappedLinuxAccounts(context.Background(), daemonDB)
		names := unionLinuxAccounts(accounts, mapped)
		badGroups := accountsWithUnresolvedGroups(names, lookupLinuxAccount)
		badRoles := accountsWithUnalignedRole(mapped, lookupLinuxAccount, cfg.Auth.AdminGroup, cfg.Auth.UserGroup)
		baseNote := ""
		if listErr != nil {
			baseNote = fmt.Sprintf(" (the accounts under %s could not be listed: %v)", *linuxHome, listErr)
		}
		switch {
		case listErr != nil && mappedErr != nil:
			add("warn", "linux.groups", fmt.Sprintf("cannot list the Linux accounts Yubeos knows (%v; %v): their supplementary groups were not checked", listErr, mappedErr))
		case len(badGroups) > 0:
			add("fail", "linux.groups", fmt.Sprintf("%s: a supplementary group id here is not a group on this machine, so a role change from Settings → Access or `yubeosctl user add --admin` fails (usermod would replace the group list and drop that membership); repair /etc/group with the original group, or remove the membership by hand with `usermod -G <groups> <account>`%s", strings.Join(badGroups, "; "), baseNote))
		case len(names) == 0:
			add("ok", "linux.groups", fmt.Sprintf("no Linux account Yubeos knows yet (under %s or mapped in the database): yubeos-userd creates them from Settings → Access%s", *linuxHome, baseNote))
		default:
			add("ok", "linux.groups", fmt.Sprintf("every Linux account Yubeos knows (%d) has resolvable supplementary groups%s", len(names), baseNote))
		}
		switch {
		case mappedErr != nil:
			add("warn", "linux.role", fmt.Sprintf("cannot read the account mappings from %s (%v): the Linux groups were not compared with the stored roles", daemonDB, mappedErr))
		case len(badRoles) > 0:
			add("fail", "linux.role", fmt.Sprintf("%s: the Linux group does not match the role stored in Yubeos (the state a role change whose usermod failed leaves behind), so the terminal and SMB see different permissions from the rest of Yubeos; retry the change from Settings → Access, or align the group with `usermod --groups <groups> <account>`", strings.Join(badRoles, "; ")))
		case len(mapped) == 0:
			add("ok", "linux.role", "no account maps a Linux identity yet: there is no Linux group to compare with a role")
		default:
			add("ok", "linux.role", fmt.Sprintf("the Linux group of every mapped account (%d) matches its role", len(mapped)))
		}
		checks = append(checks, auditChainCheck(context.Background(), daemonDB))
		checks = append(checks, rootsWritableCheck(cfg.Files.RootPaths(), filepath.Join(*dropinDir, sysdunit.DropInName)))
		if open := rootsWithoutGroups(cfg.Files); len(open) > 0 {
			add("warn", "files.isolation", fmt.Sprintf("%s has no groups: every account with a mapped Linux identity can read and write it (accounts that live only in Yubeos need a rule); add groups to files.roots to isolate it", strings.Join(open, ", ")))
		}
		for _, p := range rootsWithMissingGroups(cfg.Files, linuxGroupExists) {
			add("warn", "files.groups", fmt.Sprintf("%s names %s, which is not a group on this machine (/etc/group): no account belongs to it, so the root is hidden from everyone; fix the name or create the group with `sudo addgroup %s`", p.Path, quoteList(p.Groups), p.Groups[0]))
		}
		checks = append(checks, sambaIncludeCheck("/etc/samba/smb.conf", "/etc/samba/yubeos.conf"))
	}

	if *remote && err == nil {
		checks = append(checks, remoteChecks(cfg, c.stateDir)...)
	}

	code := 0
	for _, ch := range checks {
		mark := map[string]string{"ok": "✔", "warn": "!", "fail": "✘"}[ch.level]
		fmt.Fprintf(out, "[%s] %-18s %s\n", mark, ch.name, ch.detail)
		if ch.level == "fail" {
			code = 1
		}
	}
	return code
}

func auditCmd(args []string, out, errw io.Writer) int {
	if len(args) < 1 || args[0] != "verify" {
		fmt.Fprint(errw, usage)
		return 2
	}
	fs := flag.NewFlagSet("audit verify", flag.ContinueOnError)
	fs.SetOutput(errw)
	var c common
	c.flags(fs)
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	ctx := context.Background()
	d, err := db.OpenReadOnly(ctx, filepath.Join(c.stateDir, "yubeos.db"))
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1
	}
	defer d.Close()
	n, err := audit.New(d, nil, nil).Verify(ctx)
	if err != nil {
		fmt.Fprintf(errw, "audit chain BROKEN after %d valid entries: %v\n", n, err)
		return 1
	}
	fmt.Fprintf(out, "audit chain intact: %d entries verified\n", n)
	return 0
}

// defaultConfigPath returns the configuration the package installs when --config was not given, so a backup
// includes it without the administrator repeating the path.
func defaultConfigPath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if _, err := os.Stat("/etc/yubeos/config.yaml"); err == nil {
		return "/etc/yubeos/config.yaml"
	}
	return ""
}

// daemonActive reports whether the packaged daemon is running: replacing its database underneath it would corrupt
// the live state, so restore refuses unless --force is given.
func daemonActive() bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	return exec.Command("systemctl", "is-active", "--quiet", "yubeosd").Run() == nil
}

// backupCmd exports the daemon database and the configuration (not credentials, not file data).
func backupCmd(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(errw)
	var c common
	c.flags(fs)
	outPath := fs.String("out", "", "archive path (default yubeos-backup-<UTC timestamp>.tar.gz in the current directory)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *outPath == "" {
		*outPath = "yubeos-backup-" + time.Now().UTC().Format("20060102-150405") + ".tar.gz"
	}
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(c.stateDir, "yubeos.db"), db.Migrations(), slog.Default())
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl: backup:", err)
		return 1
	}
	defer d.Close()
	f, err := os.OpenFile(*outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl: backup:", err)
		return 1
	}
	cfgPath := defaultConfigPath(c.configPath)
	if err := backup.Export(ctx, d, cfgPath, version.Version, time.Now(), f); err != nil {
		_ = f.Close()
		_ = os.Remove(*outPath) // never leave a half-written archive that looks usable
		fmt.Fprintln(errw, "yubeosctl: backup:", err)
		return 1
	}
	if err := f.Close(); err != nil {
		fmt.Fprintln(errw, "yubeosctl: backup:", err)
		return 1
	}
	fmt.Fprintf(out, "backup written: %s\n", *outPath)
	if cfgPath == "" {
		fmt.Fprintln(out, "configuration: not found (only the database was archived)")
	} else {
		fmt.Fprintf(out, "configuration: %s\n", cfgPath)
	}
	fmt.Fprintln(out, "not included: credentials (helper store), file data, add-on volumes")
	return 0
}

// restoreCmd validates an archive completely and only then replaces the state; it always keeps the database it
// replaces.
func restoreCmd(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(errw)
	var c common
	c.flags(fs)
	restoreConfig := fs.Bool("restore-config", false, "also replace the live configuration with the archived one")
	force := fs.Bool("force", false, "restore even when yubeosd appears to be running (unsafe)")
	// The usage line puts the archive first (`restore <archive> [flags]`), while the flag package stops at the first
	// non-flag argument: take the archive out before parsing so both spellings work.
	archive := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		archive = args[0]
		args = args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if archive == "" && fs.NArg() == 1 {
		archive = fs.Arg(0)
	}
	if archive == "" || fs.NArg() > 1 {
		fmt.Fprint(errw, usage)
		return 2
	}
	latest, err := db.LatestMigration(db.Migrations())
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl: restore:", err)
		return 1
	}
	res, err := backup.Restore(archive, backup.Options{
		StateDir: c.stateDir, ConfigPath: defaultConfigPath(c.configPath), RestoreConfig: *restoreConfig, LatestSchema: latest,
		DaemonRunning: func() bool { return !*force && daemonActive() },
	})
	switch {
	case errors.Is(err, backup.ErrDaemonRunning):
		fmt.Fprintln(errw, "yubeosctl: restore: yubeosd is running — run `systemctl stop yubeosd` first (or pass --force if you know it is not this host's daemon)")
		return 1
	case errors.Is(err, backup.ErrNewerSchema):
		fmt.Fprintf(errw, "yubeosctl: restore: the archive needs a newer Yubeos: %v\n", err)
		return 1
	case err != nil:
		fmt.Fprintln(errw, "yubeosctl: restore:", err)
		return 1
	}
	fmt.Fprintf(out, "restored: %s (members: %s)\n", filepath.Join(c.stateDir, "yubeos.db"), strings.Join(res.Members, ", "))
	if res.PreRestoreBackup != "" {
		fmt.Fprintf(out, "previous database kept as: %s\n", res.PreRestoreBackup)
	}
	if res.ConfigRestored != "" {
		fmt.Fprintf(out, "configuration restored: %s\n", res.ConfigRestored)
	} else if res.ConfigSavedAs != "" {
		fmt.Fprintf(out, "configuration from the archive saved as: %s (not applied; use --restore-config)\n", res.ConfigSavedAs)
	}
	fmt.Fprintln(out, "next: systemctl start yubeosd")
	return 0
}

// remoteChecks mirrors the readiness list of Settings → Security → Remote access.
func remoteChecks(cfg config.Config, stateDir string) []check {
	lvl := func(ok bool, failLevel string) string {
		if ok {
			return "ok"
		}
		return failLevel
	}
	want := cfg.Server.Exposure == "remote"
	failL := "warn"
	if want {
		failL = "fail"
	}
	var out []check
	out = append(out, check{"ok", "exposure", "server.exposure=" + cfg.Server.Exposure})
	out = append(out,
		check{lvl(len(cfg.Server.AllowedHosts) > 0, failL), "allowedHosts", fmt.Sprintf("%v", cfg.Server.AllowedHosts)},
		check{lvl(cfg.Server.TLS.Mode != "selfsigned" || cfg.Server.BehindProxy, failL), "trusted TLS", tlsCheckDetail(cfg.Server)},
		check{lvl(cfg.Auth.Mode == "native", failL), "auth mode", cfg.Auth.Mode},
		check{lvl(cfg.Auth.Require2FA == "all", failL), "2FA policy", "auth.require2fa=" + cfg.Auth.Require2FA},
		check{lvl(!cfg.Auth.AllowRoot, failL), "root login", fmt.Sprintf("auth.allowRoot=%v", cfg.Auth.AllowRoot)},
	)
	if _, err := os.Stat(filepath.Join(stateDir, "lockdown")); err == nil {
		out = append(out, check{"warn", "lockdown", "ON — remote requests are refused (yubeosctl lockdown off)"})
	} else {
		out = append(out, check{"ok", "lockdown", "off"})
	}
	return out
}

func lockdownCmd(args []string, out, errw io.Writer) int {
	if len(args) < 1 || (args[0] != "on" && args[0] != "off" && args[0] != "status") {
		fmt.Fprint(errw, usage)
		return 2
	}
	fs := flag.NewFlagSet("lockdown", flag.ContinueOnError)
	fs.SetOutput(errw)
	var c common
	c.flags(fs)
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	flagFile := filepath.Join(c.stateDir, "lockdown")
	_, statErr := os.Stat(flagFile)
	switch args[0] {
	case "status":
		if statErr == nil {
			fmt.Fprintln(out, "lockdown: ON (remote requests are refused)")
		} else {
			fmt.Fprintln(out, "lockdown: off")
		}
	case "on":
		if err := os.WriteFile(flagFile, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644); err != nil { //nolint:gosec // must be readable by the unprivileged daemon
			fmt.Fprintln(errw, "yubeosctl:", err)
			return 1
		}
		fmt.Fprintln(out, "lockdown ON: every request from a remote origin is now refused (local and overlay networks keep working).")
	case "off":
		if err := os.Remove(flagFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(errw, "yubeosctl:", err)
			return 1
		}
		fmt.Fprintln(out, "lockdown off: remote access follows the configuration again.")
	}
	return 0
}

func statusCmd(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(errw)
	var c common
	c.flags(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fmt.Fprintf(out, "yubeosctl %s (%s)\n", version.Version, version.Commit)
	if cfg, err := c.loadConfig(); err != nil {
		fmt.Fprintln(out, "config:   INVALID —", err)
	} else {
		fmt.Fprintf(out, "config:   exposure=%s tls=%s require2fa=%s trustedDeviceDays=%d\n", cfg.Server.Exposure, cfg.Server.TLS.Mode, cfg.Auth.Require2FA, cfg.Auth.TrustedDeviceDays)
	}
	if _, err := os.Stat(filepath.Join(c.stateDir, "lockdown")); err == nil {
		fmt.Fprintln(out, "lockdown: ON")
	} else {
		fmt.Fprintln(out, "lockdown: off")
	}
	var pong struct {
		Version string `json:"version"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := priv.NewClient(c.socket).Call(ctx, "system.ping", priv.Meta{Actor: "yubeosctl"}, nil, &pong); err != nil {
		fmt.Fprintln(out, "helper:   unreachable")
		return 1
	}
	fmt.Fprintln(out, "helper:   yubeos-priv", pong.Version)
	return 0
}

// reset2FA removes TOTP and recovery codes (helper), passkeys and trusted devices (daemon database) and ends the
// user's sessions. Being root on the machine is the root of trust (docs/AUTHENTICATION.md §9).
func reset2FA(c *common, name string, out, errw io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cl := priv.NewClient(c.socket)
	if err := cl.Call(ctx, "auth.totp.remove", priv.Meta{Actor: "yubeosctl"}, map[string]string{"username": name}, nil); err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1
	}
	if err := cl.Call(ctx, "auth.recovery.regenerate", priv.Meta{Actor: "yubeosctl"}, map[string]string{"username": name}, nil); err == nil {
		// regenerate then discard: recovery codes of a reset account must not stay usable
		_ = cl.Call(ctx, "auth.totp.remove", priv.Meta{Actor: "yubeosctl"}, map[string]string{"username": name}, nil)
	}
	d, err := db.Open(ctx, filepath.Join(c.stateDir, "yubeos.db"), db.Migrations(), slog.Default())
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1
	}
	defer d.Close()
	if err := resetFactors(ctx, d, name); err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1
	}
	fmt.Fprintf(out, "Second factors of %s removed; sessions and trusted devices revoked.\nThe user can sign in from the LOCAL network and will be asked to enrol again.\n", name)
	return 0
}

// resetFactors ends the account's sessions and removes its passkeys and trusted devices from the daemon database, then
// records the change: the Access page audits the same operation, and a reset from the console must not be invisible in
// the chain. The helper side (TOTP secret, recovery codes) is removed by the caller first.
func resetFactors(ctx context.Context, d *db.DB, name string) error {
	for _, q := range []string{
		`DELETE FROM passkeys WHERE username=?`,
		`UPDATE trusted_devices SET revoked_at=strftime('%s','now')*1000, revoke_reason='admin-2fa-reset' WHERE username=? AND revoked_at IS NULL`,
		`DELETE FROM sessions WHERE username=?`,
		`UPDATE users_meta SET has_2fa=0 WHERE username=?`,
	} {
		if _, err := d.ExecContext(ctx, q, name); err != nil {
			return err
		}
	}
	if err := auditCLI(ctx, d, "user.2fa.reset", name, map[string]any{"factors": []string{"totp", "recovery", "passkeys", "trusted-devices"}}); err != nil {
		return fmt.Errorf("the factors were removed but the audit entry could not be written: %w", err)
	}
	return nil
}

// rootGroupProblem is one configured root that names groups this machine does not have, and the missing names.
type rootGroupProblem struct {
	Path   string
	Groups []string
}

// rootsWithMissingGroups reports every group listed in files.roots that is absent from /etc/group. A typo there is not a
// configuration error (configuration validation cannot know the machine's groups), but it silently hides the root from
// every account, the admin included: doctor names it so the cause is visible. Roots are reported in configuration order
// and each group once.
func rootsWithMissingGroups(f config.Files, groupExists func(string) bool) []rootGroupProblem {
	var out []rootGroupProblem
	seen := map[string]map[string]bool{}
	for _, r := range f.Roots {
		for _, g := range r.Groups {
			if seen[r.Path] == nil {
				seen[r.Path] = map[string]bool{}
			}
			if seen[r.Path][g] || groupExists(g) {
				continue
			}
			seen[r.Path][g] = true
			if n := len(out); n > 0 && out[n-1].Path == r.Path {
				out[n-1].Groups = append(out[n-1].Groups, g)
				continue
			}
			out = append(out, rootGroupProblem{Path: r.Path, Groups: []string{g}})
		}
	}
	return out
}

// accountsWithUnresolvedGroups names the accounts whose supplementary group ids the passwd database lists but that
// answer no group name: the state linuxacct.SetRole refuses, because `usermod --groups` replaces the whole list and would
// drop that membership. Each entry is "name (gid, gid)", so the message says which id to repair.
func accountsWithUnresolvedGroups(names []string, lookup func(string) (linuxacct.Account, bool)) []string {
	var out []string
	for _, n := range names {
		acct, ok := lookup(n)
		if !ok || len(acct.UnresolvedGroups) == 0 {
			continue
		}
		out = append(out, fmt.Sprintf("%s (%s)", n, strings.Join(acct.UnresolvedGroups, ", ")))
	}
	return out
}

// linuxMapping is one Linux account the daemon database maps, with the role the row gives it.
type linuxMapping struct {
	User  string
	Admin bool
}

// mappedLinuxAccounts reads the mappings from the daemon database, so the checks also cover an account created by hand
// outside the managed base and mapped in Settings → Access. A database that does not exist yet (a fresh installation)
// maps nothing and is not an error.
func mappedLinuxAccounts(ctx context.Context, path string) ([]linuxMapping, error) {
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	d, err := db.OpenReadOnly(ctx, path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	accts, err := (identity.SQLStore{DB: d.DB}).Accounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]linuxMapping, 0, len(accts))
	for _, a := range accts {
		if a.LinuxUser != "" {
			out = append(out, linuxMapping{User: a.LinuxUser, Admin: a.Role == identity.Admin})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].User < out[j].User })
	return out, nil
}

// unionLinuxAccounts names every account exactly once: the directories under the managed base first, then the accounts
// the database maps, sorted so two runs print the same line.
func unionLinuxAccounts(listed []string, mapped []linuxMapping) []string {
	seen := make(map[string]bool, len(listed)+len(mapped))
	out := make([]string, 0, len(listed)+len(mapped))
	for _, n := range listed {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, m := range mapped {
		if !seen[m.User] {
			seen[m.User] = true
			out = append(out, m.User)
		}
	}
	sort.Strings(out)
	return out
}

// accountsWithUnalignedRole names the mapped accounts whose Linux group does not agree with the role the row stores: the
// terminal and SMB would grant them what the rest of Yubeos denies, or the other way round. Each entry says both sides,
// so the administrator knows which one to change.
func accountsWithUnalignedRole(mapped []linuxMapping, lookup func(string) (linuxacct.Account, bool), adminGroup, userGroup string) []string {
	var out []string
	for _, m := range mapped {
		acct, ok := lookup(m.User)
		if !ok || linuxacct.RoleAligned(acct, m.Admin, adminGroup, userGroup) {
			continue
		}
		role := "user"
		if m.Admin {
			role = "admin"
		}
		out = append(out, fmt.Sprintf("%s (Yubeos %s, Linux %s)", m.User, role, linuxYubeosGroups(acct, adminGroup, userGroup)))
	}
	return out
}

// linuxYubeosGroups names the Yubeos groups the account is in, so a mismatch line says what the machine actually has.
func linuxYubeosGroups(acct linuxacct.Account, adminGroup, userGroup string) string {
	var out []string
	for _, want := range []string{adminGroup, userGroup} {
		if want == "" {
			continue
		}
		in := acct.PrimaryGroup == want
		for _, g := range acct.Groups {
			if g == want {
				in = true
				break
			}
		}
		if in {
			out = append(out, want)
		}
	}
	if len(out) == 0 {
		return "no Yubeos group"
	}
	return strings.Join(out, ", ")
}

// auditChainCheck verifies the hash chain SECURITY.md §7 relies on. A missing database is a warning (there is nothing to
// verify yet), an unreadable one a warning (this check did not run), and a broken chain a failure: rows were modified,
// removed or reordered, so the log cannot be trusted until that is explained.
// schemaCheck compares the database's applied migration with the binary's newest one. A database ahead of the binary
// means an older package was installed over a newer one; migrations are forward-only, so that must be fixed before
// the daemon starts (docs/RELEASE.md §1: roll back the package, or restore the pre-migrate backup).
func schemaCheck(ctx context.Context, path string, latest int) check {
	if _, err := os.Stat(path); err != nil {
		return check{"warn", "schema", fmt.Sprintf("%s: %v", path, err)}
	}
	d, err := db.OpenReadOnly(ctx, path)
	if err != nil {
		return check{"fail", "schema", fmt.Sprintf("cannot open %s: %v", path, err)}
	}
	defer d.Close()
	var applied int
	if err := d.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&applied); err != nil {
		return check{"fail", "schema", fmt.Sprintf("cannot read schema_migrations: %v", err)}
	}
	switch {
	case applied > latest:
		return check{"fail", "schema", fmt.Sprintf("the database is at schema %d but this binary knows %d: reinstall the newer package (a pre-migrate backup is next to the database)", applied, latest)}
	case applied < latest:
		return check{"warn", "schema", fmt.Sprintf("the database is at schema %d and this binary migrates it to %d on start (a pre-migrate backup is written first)", applied, latest)}
	}
	return check{"ok", "schema", fmt.Sprintf("database schema %d matches this binary", applied)}
}

func auditChainCheck(ctx context.Context, path string) check {
	d, err := db.OpenReadOnly(ctx, path)
	if errors.Is(err, os.ErrNotExist) {
		return check{"warn", "audit", "no daemon database at " + path + " yet: the audit chain was not verified"}
	}
	if err != nil {
		return check{"warn", "audit", fmt.Sprintf("cannot read %s (%v): the audit chain was not verified", path, err)}
	}
	defer d.Close()
	n, err := audit.New(d, nil, nil).Verify(ctx)
	if err != nil {
		return check{"fail", "audit", fmt.Sprintf("the audit chain is BROKEN after %d valid entries (%v): rows were modified, removed or reordered, so the log cannot be trusted until this is explained (SECURITY.md §7); keep a copy of %s before repairing anything", n, err, path)}
	}
	return check{"ok", "audit", fmt.Sprintf("the audit chain is intact (%d entries verified)", n)}
}

// linuxGroupExists resolves a group through os/user, i.e. /etc/group (no cgo, no NSS plugins), the same source the
// File Explorer uses to decide who sees a root.
func linuxGroupExists(name string) bool {
	_, err := user.LookupGroup(name)
	return err == nil
}

// quoteList renders group names as `"a"` or `"a", "b"`.
func quoteList(names []string) string {
	q := make([]string, 0, len(names))
	for _, n := range names {
		q = append(q, strconv.Quote(n))
	}
	return strings.Join(q, ", ")
}

// rootsWithoutGroups lists the roots every signed-in user can reach: the string form and an object without groups both
// mean "visible to everyone" (ROADMAP Item 7 stage 1), which doctor reports until an admin assigns groups.
func rootsWithoutGroups(f config.Files) []string {
	var out []string
	for _, r := range f.Roots {
		if len(r.Groups) == 0 {
			out = append(out, r.Path)
		}
	}
	return out
}

// rootsWritableCheck tells whether the File Explorer can actually write under files.roots: yubeos-priv.service, which
// starts the per-user file worker, has ProtectSystem=strict, so the roots must be listed in ReadWritePaths= by the
// generated drop-in of that unit.
func rootsWritableCheck(roots []string, dropinPath string) check {
	res, err := sysdunit.RenderRootsDropIn(roots)
	if err != nil {
		return check{"fail", "files.roots", err.Error()}
	}
	if len(res.Skipped) > 0 {
		s := res.Skipped[0]
		return check{"warn", "files.roots", fmt.Sprintf("%s stays read-only: %s", s.Path, s.Reason)}
	}
	if state := dropinState(dropinPath, res.Content); state != "" {
		return check{"warn", "files.roots", fmt.Sprintf("%s %s; fix: sudo yubeosctl dropin --reload", dropinPath, state)}
	}
	return check{"ok", "files.roots", fmt.Sprintf("%d root(s) writable for the file worker through %s (%s)", len(res.Writable), sysdunit.Unit, dropinPath)}
}

// sambaIncludeCheck: Samba only reads /etc/samba/yubeos.conf (the generated shares) if smb.conf includes it.
func sambaIncludeCheck(smbConf, included string) check {
	data, err := os.ReadFile(smbConf)
	if os.IsNotExist(err) {
		return check{"ok", "samba include", "Samba is not installed (no " + smbConf + "); SMB shares are not available"}
	}
	if err != nil {
		return check{"warn", "samba include", err.Error()}
	}
	for _, line := range strings.Split(string(data), "\n") {
		l := strings.TrimSpace(line)
		if k, v, ok := strings.Cut(l, "="); ok && strings.TrimSpace(k) == "include" && strings.TrimSpace(v) == included {
			return check{"ok", "samba include", smbConf + " includes " + included}
		}
	}
	return check{"warn", "samba include", fmt.Sprintf("%s does not include %s, so Samba never reads the shares Yubeos generates; fix: sudo /usr/libexec/yubeos/yubeos-samba-include add", smbConf, included)}
}

// tlsCheckDetail says where TLS ends: a self-signed certificate is acceptable in remote mode only when a trusted
// proxy in front of the daemon terminates TLS (docs/REMOTE-ACCESS.md §6), so the check must not call it "trusted".
func tlsCheckDetail(s config.Server) string {
	if s.TLS.Mode == "selfsigned" && s.BehindProxy {
		return "TLS ends at the trusted proxy (behindProxy=true)"
	}
	return "tls.mode=" + s.TLS.Mode
}
