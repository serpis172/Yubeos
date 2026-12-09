package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/serpis172/Yubeos/internal/audit"
	"github.com/serpis172/Yubeos/internal/db"
	"github.com/serpis172/Yubeos/internal/identity"
	"github.com/serpis172/Yubeos/internal/linuxacct"
)

func runCtl(args ...string) (int, string, string) {
	var out, errw bytes.Buffer
	code := run(args, &out, &errw)
	return code, out.String(), errw.String()
}

func TestUsageAndVersion(t *testing.T) {
	if code, out, _ := runCtl("version"); code != 0 || !strings.Contains(out, "yubeosctl") {
		t.Fatalf("version: %d %q", code, out)
	}
	if code, _, errw := runCtl(); code != 2 || !strings.Contains(errw, "Usage") {
		t.Fatalf("no args: %d %q", code, errw)
	}
	if code, _, errw := runCtl("frobnicate"); code != 2 || !strings.Contains(errw, "unknown command") {
		t.Fatalf("unknown: %d %q", code, errw)
	}
	if code, out, _ := runCtl("help"); code != 0 || !strings.Contains(out, "user add") {
		t.Fatalf("help: %d", code)
	}
}

func TestUserCommandValidation(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "none.sock")
	cases := map[string][]string{
		"missing name":       {"user", "add"},
		"bad action":         {"user", "delete", "bob"},
		"invalid account":    {"user", "add", "../etc", "--socket", sock},
		"no such linux user": {"user", "add", "definitely-not-a-user-xyz", "--socket", sock},
		"linux with reset":   {"user", "reset", "root", "--linux"},
	}
	for name, args := range cases {
		if code, _, _ := runCtl(args...); code == 0 {
			t.Errorf("%s must fail", name)
		}
	}
	// an existing account but no helper: a clear, non-zero failure
	code, _, errw := runCtl("user", "add", "root", "--socket", sock)
	if code == 0 || !strings.Contains(errw, "helper") {
		t.Fatalf("helper missing must be explained: %d %q", code, errw)
	}
}

// An account whose password lives in Yubeos must never get a setup link (it would write a credential nothing checks)
// nor a Linux password reset: the role is the one thing the CLI changes, in the daemon database.
func TestYubeosAccountSkipsSetupLinksAndUpdatesTheRole(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	path := filepath.Join(dir, "yubeos.db")
	d, err := db.Open(ctx, path, db.Migrations(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (identity.SQLStore{DB: d.DB}).PutAccount(ctx, identity.Account{Username: "pluto", UID: 1001, Role: identity.User, Enabled: true, Source: identity.SourceYubeos}); err != nil {
		t.Fatal(err)
	}
	d.Close()
	sock := filepath.Join(dir, "none.sock")

	code, out, errw := runCtl("user", "add", "pluto", "--state-dir", dir, "--socket", sock)
	if code != 0 || !strings.Contains(out, "password stored in Yubeos") || strings.Contains(out, "setup?token") {
		t.Fatalf("add: %d %q %q", code, out, errw)
	}
	code, out, errw = runCtl("user", "add", "pluto", "--admin", "--state-dir", dir, "--socket", sock)
	if code != 0 || !strings.Contains(out, "now a Yubeos administrator") || strings.Contains(out, "setup?token") {
		t.Fatalf("add --admin: %d %q %q", code, out, errw)
	}
	if code, out, errw = runCtl("user", "reset", "pluto", "--state-dir", dir, "--socket", sock); code != 1 ||
		!strings.Contains(errw, "Settings → Access") || strings.Contains(out, "setup?token") {
		t.Fatalf("reset: %d %q %q", code, out, errw)
	}

	ro, err := db.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	acct, ok, err := identity.SQLStore{DB: ro.DB}.Account(ctx, "pluto")
	if err != nil || !ok || acct.Role != identity.Admin || acct.Source != identity.SourceYubeos {
		t.Fatalf("stored account = %+v, %v, %v", acct, ok, err)
	}
	// The promotion is in the audit chain, next to the entries the Access page writes.
	var action, actor, target, result, params string
	if err := ro.QueryRowContext(ctx, `SELECT action, actor, target, result, COALESCE(params,'') FROM audit_log WHERE action='user.update'`).
		Scan(&action, &actor, &target, &result, &params); err != nil {
		t.Fatalf("role change not audited: %v", err)
	}
	if actor != "yubeosctl" || target != "pluto" || result != audit.OK || !strings.Contains(params, `"admin"`) || !strings.Contains(params, "yubeosctl") {
		t.Fatalf("role audit entry = %s %s %s %s %s", action, actor, target, result, params)
	}
	_ = ro.Close()

	rw, err := db.Open(ctx, path, db.Migrations(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// A 2FA reset from the console is audited too (the helper half is not part of this test).
	if err := resetFactors(ctx, rw, "pluto"); err != nil {
		t.Fatalf("reset factors: %v", err)
	}
	var n int
	if err := rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE action='user.2fa.reset' AND actor='yubeosctl' AND target='pluto'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("2FA reset audit entries = %d, %v", n, err)
	}
	if verified, err := audit.New(rw, nil, nil).Verify(ctx); err != nil || verified != 2 {
		t.Fatalf("audit chain = %d, %v", verified, err)
	}

	// A Linux-backed account keeps the historical path: the database row does not intercept it.
	if _, err := (identity.SQLStore{DB: rw.DB}).PutAccount(ctx, identity.Account{Username: "linus", UID: 1002, Role: identity.User, Enabled: true, Source: identity.SourceLinux, LinuxUser: "definitely-not-a-user-xyz"}); err != nil {
		t.Fatal(err)
	}
	rw.Close()
	if code, _, errw = runCtl("user", "add", "linus", "--state-dir", dir, "--socket", sock); code == 0 || strings.Contains(errw, "password stored in Yubeos") {
		t.Fatalf("a Linux account was intercepted: %d %q", code, errw)
	}
}

// `user add --linux` gives an account that lives only in Yubeos the Linux account the terminal and Samba run as, and
// maps it in the same audited row; an account that already has one is left alone. The useradd half needs root and the
// Yubeos groups, so where they are absent the test checks that it stops before touching the database.
func TestLinuxFlagCreatesAndMapsTheMissingLinuxAccount(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	path := filepath.Join(dir, "yubeos.db")
	d, err := db.Open(ctx, path, db.Migrations(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store := identity.SQLStore{DB: d.DB}
	for _, a := range []identity.Account{
		{Username: "pluto", UID: 1001, Role: identity.User, Enabled: true, Source: identity.SourceYubeos},
		{Username: "zeus", UID: 1002, Role: identity.User, Enabled: true, Source: identity.SourceYubeos, LinuxUser: "zeus"},
	} {
		if _, err := store.PutAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	sock := filepath.Join(dir, "none.sock")

	code, out, errw := runCtl("user", "add", "zeus", "--linux", "--state-dir", dir, "--socket", sock)
	if code != 0 || !strings.Contains(out, "already runs as the Linux account zeus") {
		t.Fatalf("already mapped: %d %q %q", code, out, errw)
	}
	if code, _, errw := runCtl("user", "reset", "pluto", "--linux", "--state-dir", dir, "--socket", sock); code != 2 ||
		!strings.Contains(errw, "--linux is only valid") {
		t.Fatalf("reset --linux: %d %q", code, errw)
	}
	// Without --linux the Yubeos account is still left alone.
	if code, out, _ := runCtl("user", "add", "pluto", "--state-dir", dir, "--socket", sock); code != 0 || !strings.Contains(out, "password stored in Yubeos") {
		t.Fatalf("without --linux: %d %q", code, out)
	}
	if _, err := user.LookupGroup("yubeos-admin"); err == nil {
		t.Skip("this machine has the Yubeos groups: the useradd half needs a lab host")
	}
	code, _, errw = runCtl("user", "add", "pluto", "--linux", "--state-dir", dir, "--socket", sock)
	if code != 1 || !strings.Contains(errw, "does not exist") {
		t.Fatalf("--linux without the groups: %d %q", code, errw)
	}
	// Nothing was mapped by the failed attempt.
	ro, err := db.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	acct, ok, err := identity.SQLStore{DB: ro.DB}.Account(ctx, "pluto")
	if err != nil || !ok || acct.LinuxUser != "" {
		t.Fatalf("after a failed --linux: %+v %v %v", acct, ok, err)
	}
}

// The group a Linux account joins follows the role and comes from the configuration, in both CLI paths: creating the
// account (`--linux`) and moving it when `--admin` promotes an account that already has one. useradd/usermod are
// stubbed (a test cannot create accounts); what matters is the group each path asks for, and that a failed move is
// reported instead of claimed as done.
func TestLinuxGroupPathsFollowTheRoleAndTheConfiguration(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("auth:\n  adminGroup: staff-admins\n  userGroup: staff-users\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(ctx, filepath.Join(dir, "yubeos.db"), db.Migrations(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store := identity.SQLStore{DB: d.DB}
	for _, a := range []identity.Account{
		{Username: "pluto", UID: 1001, Role: identity.User, Enabled: true, Source: identity.SourceYubeos},
		{Username: "mira", UID: 1002, Role: identity.User, Enabled: true, Source: identity.SourceYubeos, LinuxUser: "mira"},
		{Username: "zeus", UID: 1003, Role: identity.Admin, Enabled: true, Source: identity.SourceYubeos, LinuxUser: "zeus"},
	} {
		if _, err := store.PutAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	sock := filepath.Join(dir, "none.sock")

	oldAdd, oldRole := addLinuxAccount, setLinuxRole
	t.Cleanup(func() { addLinuxAccount, setLinuxRole = oldAdd, oldRole })
	var created, roles []string
	addLinuxAccount = func(name, group string) (linuxacct.Account, error) {
		created = append(created, name+":"+group)
		return linuxacct.Account{Name: name, Home: filepath.Join(dir, "homes", name)}, nil
	}
	var roleErr error
	setLinuxRole = func(_ context.Context, name string, admin bool, opts linuxacct.Options) error {
		roles = append(roles, fmt.Sprintf("%s:%v:%s:%s", name, admin, opts.AdminGroup, opts.UserGroup))
		return roleErr
	}
	ctl := func(args ...string) (int, string, string) {
		return runCtl(append(args, "--config", cfg, "--state-dir", dir, "--socket", sock)...)
	}

	// An account that lives only in Yubeos and has no Linux account: --linux creates it in the ordinary group.
	code, out, errw := ctl("user", "add", "pluto", "--linux")
	if code != 0 || !strings.Contains(out, "group staff-users") {
		t.Fatalf("create: %d %q %q", code, out, errw)
	}
	if strings.Join(created, ",") != "pluto:staff-users" || len(roles) != 0 {
		t.Fatalf("created = %v, roles = %v", created, roles)
	}

	// --admin moves that account, with the administrator group from the same configuration.
	code, out, errw = ctl("user", "add", "pluto", "--linux", "--admin")
	if code != 0 || !strings.Contains(out, "now in group staff-admins") {
		t.Fatalf("promote: %d %q %q", code, out, errw)
	}
	if strings.Join(roles, ",") != "pluto:true:staff-admins:staff-users" || len(created) != 1 {
		t.Fatalf("roles = %v, created = %v", roles, created)
	}

	// An account that is already an administrator has nothing to move.
	if code, out, _ := ctl("user", "add", "zeus", "--admin"); code != 0 || !strings.Contains(out, "already a Yubeos administrator") {
		t.Fatalf("already admin: %d %q", code, out)
	}
	if len(roles) != 1 {
		t.Fatalf("roles = %v, want no new call", roles)
	}

	// A new person's Linux account joins the administrator group when --admin asked for it. The setup link then fails
	// (no helper in a test), which the exit code says.
	code, out, errw = ctl("user", "add", "grpcheck", "--linux", "--admin")
	if code != 1 || !strings.Contains(out, "Created the Linux account grpcheck") || !strings.Contains(out, "group staff-admins") {
		t.Fatalf("new account: %d %q %q", code, out, errw)
	}
	if strings.Join(created, ",") != "pluto:staff-users,grpcheck:staff-admins" {
		t.Fatalf("created = %v", created)
	}

	// The role is stored, the usermod is not: the command says so instead of claiming success.
	roleErr = errors.New("usermod: group 'video' does not exist")
	code, _, errw = ctl("user", "add", "mira", "--admin")
	if code != 1 || !strings.Contains(errw, "kept the ordinary group") || !strings.Contains(errw, "does not exist") {
		t.Fatalf("failed move: %d %q", code, errw)
	}
	if roles[len(roles)-1] != "mira:true:staff-admins:staff-users" {
		t.Fatalf("roles = %v", roles)
	}
}

func TestDoctorFailsWithoutHelperAndReportsEachCheck(t *testing.T) {
	d := t.TempDir()
	code, out, _ := runCtl("doctor", "--socket", filepath.Join(d, "x.sock"), "--priv-state-dir", d, "--state-dir", d, "--linux-home", filepath.Join(d, "homes"))
	if code != 1 || !strings.Contains(out, "helper") || !strings.Contains(out, "configuration") || !strings.Contains(out, "linux.groups") {
		t.Fatalf("doctor: %d\n%s", code, out)
	}
}

// doctor names and fails on an account in that state, instead of leaving the role change to fail later with no hint.
func TestDoctorNamesAccountsWithAnUnresolvableGroup(t *testing.T) {
	d := t.TempDir()
	homes := filepath.Join(d, "homes")
	if err := os.MkdirAll(filepath.Join(homes, "bob"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := lookupLinuxAccount
	lookupLinuxAccount = func(name string) (linuxacct.Account, bool) {
		if name != "bob" {
			return linuxacct.Account{}, false
		}
		return linuxacct.Account{Name: name, UnresolvedGroups: []string{"4242"}}, true
	}
	t.Cleanup(func() { lookupLinuxAccount = old })
	code, out, _ := runCtl("doctor", "--socket", filepath.Join(d, "x.sock"), "--priv-state-dir", d, "--state-dir", d, "--linux-home", homes)
	if code != 1 || !strings.Contains(out, "[✘] linux.groups") || !strings.Contains(out, "bob (4242)") {
		t.Fatalf("doctor: %d\n%s", code, out)
	}
}

// doctor names the accounts whose supplementary group ids the machine cannot resolve: linuxacct.SetRole refuses such an
// account, so a role change would fail with nothing in the page saying why.
func TestAccountsWithUnresolvedGroups(t *testing.T) {
	lookup := func(name string) (linuxacct.Account, bool) {
		switch name {
		case "alice":
			return linuxacct.Account{Name: name, Groups: []string{"video"}}, true
		case "bob":
			return linuxacct.Account{Name: name, Groups: []string{"video"}, UnresolvedGroups: []string{"4242", "4243"}}, true
		}
		return linuxacct.Account{}, false
	}
	got := accountsWithUnresolvedGroups([]string{"alice", "bob", "gone"}, lookup)
	if len(got) != 1 || got[0] != "bob (4242, 4243)" {
		t.Fatalf("accountsWithUnresolvedGroups = %v", got)
	}
	if got := accountsWithUnresolvedGroups([]string{"alice", "gone"}, lookup); len(got) != 0 {
		t.Fatalf("healthy or missing accounts reported: %v", got)
	}
}

// A mapping can name an account created by hand outside the managed home base: doctor checks those too, otherwise the
// one account that cannot change role is exactly the one it stays quiet about.
func TestDoctorChecksMappedLinuxAccountsOutsideTheHomeBase(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(dir, "yubeos.db"), db.Migrations(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (identity.SQLStore{DB: d.DB}).PutAccount(ctx, identity.Account{Username: "carol", Role: identity.User, Enabled: true, Source: identity.SourceYubeos, LinuxUser: "carol"}); err != nil {
		t.Fatal(err)
	}
	d.Close()
	old := lookupLinuxAccount
	lookupLinuxAccount = func(name string) (linuxacct.Account, bool) {
		if name != "carol" {
			return linuxacct.Account{}, false
		}
		return linuxacct.Account{Name: name, UnresolvedGroups: []string{"4242"}}, true
	}
	t.Cleanup(func() { lookupLinuxAccount = old })
	code, out, _ := runCtl("doctor", "--socket", filepath.Join(dir, "none.sock"), "--priv-state-dir", dir, "--state-dir", dir, "--linux-home", filepath.Join(dir, "homes"))
	if code != 1 || !strings.Contains(out, "[✘] linux.groups") || !strings.Contains(out, "carol (4242)") {
		t.Fatalf("doctor: %d\n%s", code, out)
	}
}

// A role change whose usermod failed leaves the row and the Linux group disagreeing. doctor names the account with both
// sides, so the administrator knows which one moved and which change to repeat.
func TestDoctorReportsARoleTheLinuxGroupDoesNotMatch(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(dir, "yubeos.db"), db.Migrations(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (identity.SQLStore{DB: d.DB}).PutAccount(ctx, identity.Account{Username: "dave", Role: identity.Admin, Enabled: true, Source: identity.SourceYubeos, LinuxUser: "dave"}); err != nil {
		t.Fatal(err)
	}
	d.Close()
	cfg, err := (&common{}).loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	old := lookupLinuxAccount
	lookupLinuxAccount = func(name string) (linuxacct.Account, bool) {
		if name != "dave" {
			return linuxacct.Account{}, false
		}
		// The row was promoted, `usermod` failed: the Linux account is still in the ordinary group.
		return linuxacct.Account{Name: name, PrimaryGroup: cfg.Auth.UserGroup}, true
	}
	t.Cleanup(func() { lookupLinuxAccount = old })
	code, out, _ := runCtl("doctor", "--socket", filepath.Join(dir, "none.sock"), "--priv-state-dir", dir, "--state-dir", dir, "--linux-home", filepath.Join(dir, "homes"))
	want := "dave (Yubeos admin, Linux " + cfg.Auth.UserGroup + ")"
	if code != 1 || !strings.Contains(out, "[✘] linux.role") || !strings.Contains(out, want) {
		t.Fatalf("doctor: %d\n%s", code, out)
	}
}

// doctor verifies the hash chain SECURITY.md §7 relies on, so a modified audit row fails the same run that reports the
// machine's health.
func TestDoctorVerifiesTheAuditChain(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	path := filepath.Join(dir, "yubeos.db")
	d, err := db.Open(ctx, path, db.Migrations(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.New(d, nil, nil).Append(ctx, audit.Entry{Actor: "yubeosctl", Action: "user.update", Target: "bob", Result: audit.OK}); err != nil {
		t.Fatal(err)
	}
	d.Close()
	args := []string{"doctor", "--socket", filepath.Join(dir, "none.sock"), "--priv-state-dir", dir, "--state-dir", dir, "--linux-home", filepath.Join(dir, "homes")}
	// The unreachable helper makes the run exit 1 either way; this test reads the audit line.
	if _, out, _ := runCtl(args...); !strings.Contains(out, "[✔] audit") {
		t.Fatalf("intact chain not reported:\n%s", out)
	}
	d, err = db.Open(ctx, path, db.Migrations(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `UPDATE audit_log SET target='eve'`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if code, out, _ := runCtl(args...); code != 1 || !strings.Contains(out, "[✘] audit") {
		t.Fatalf("tampered chain: %d\n%s", code, out)
	}
}

func TestAuditVerifyNeedsADatabase(t *testing.T) {
	if code, _, _ := runCtl("audit", "verify", "--state-dir", t.TempDir()); code != 1 {
		t.Fatal("missing database must be an error")
	}
	if code, _, _ := runCtl("audit"); code != 2 {
		t.Fatal("usage error expected")
	}
}

func TestLockdownCommand(t *testing.T) {
	dir := t.TempDir()
	st := func(want string) {
		t.Helper()
		if code, out, _ := runCtl("lockdown", "status", "--state-dir", dir); code != 0 || !strings.Contains(out, want) {
			t.Fatalf("status want %q: %d %q", want, code, out)
		}
	}
	st("off")
	if code, out, _ := runCtl("lockdown", "on", "--state-dir", dir); code != 0 || !strings.Contains(out, "lockdown ON") {
		t.Fatalf("on: %d %q", code, out)
	}
	st("ON")
	if code, _, _ := runCtl("lockdown", "off", "--state-dir", dir); code != 0 {
		t.Fatalf("off: %d", code)
	}
	st("off")
	if code, _, _ := runCtl("lockdown", "off", "--state-dir", dir); code != 0 {
		t.Fatalf("off twice must be fine: %d", code)
	}
	if code, _, errw := runCtl("lockdown", "sideways"); code != 2 || !strings.Contains(errw, "Usage") {
		t.Fatalf("bad argument: %d %q", code, errw)
	}
}

func TestDoctorRemoteFlagsAreAccepted(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "none.sock")
	// no helper is running: doctor reports it and exits non-zero, but --remote must parse and add the remote section
	_, out, _ := runCtl("doctor", "--remote", "--socket", sock, "--state-dir", t.TempDir())
	if !strings.Contains(out, "allowedHosts") || !strings.Contains(out, "2FA policy") {
		t.Fatalf("remote checks missing: %q", out)
	}
}

func writeCfg(t *testing.T, roots string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte("files:\n  roots: "+roots+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDropinWritesChecksAndReloads(t *testing.T) {
	cfg := writeCfg(t, `["/mnt", "/srv/My Files"]`)
	dir := filepath.Join(t.TempDir(), "yubeos-priv.service.d")

	// before anything is written, --check fails and says why
	if code, _, errw := runCtl("dropin", "--config", cfg, "--dir", dir, "--check"); code != 1 || !strings.Contains(errw, "does not exist") {
		t.Fatalf("check on a missing drop-in: %d %q", code, errw)
	}
	if code, out, _ := runCtl("dropin", "--config", cfg, "--dir", dir, "--print"); code != 0 || !strings.Contains(out, "ReadWritePaths=-/mnt\n") {
		t.Fatalf("print: %d %q", code, out)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("--print wrote something")
	}

	var calls []string
	runSystemctl = func(args ...string) error { calls = append(calls, strings.Join(args, " ")); return nil }
	t.Cleanup(func() { runSystemctl = func(...string) error { return nil } })
	code, out, errw := runCtl("dropin", "--config", cfg, "--dir", dir, "--reload")
	if code != 0 || !strings.Contains(out, "wrote") {
		t.Fatalf("write: %d %q %q", code, out, errw)
	}
	// The drop-in belongs to the helper's unit: that is the process whose worker writes inside the roots.
	if strings.Join(calls, ";") != "daemon-reload;try-restart yubeos-priv.service" {
		t.Fatalf("systemctl calls: %v", calls)
	}
	got, err := os.ReadFile(filepath.Join(dir, "10-yubeos-roots.conf"))
	if err != nil || !strings.Contains(string(got), `ReadWritePaths="-/srv/My Files"`) {
		t.Fatalf("file: %v %q", err, got)
	}
	if st, _ := os.Stat(filepath.Join(dir, "10-yubeos-roots.conf")); st.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	if code, _, errw := runCtl("dropin", "--config", cfg, "--dir", dir, "--check"); code != 0 {
		t.Fatalf("check after write: %d %q", code, errw)
	}

	// the configuration changes: the installed drop-in is now stale
	cfg2 := writeCfg(t, `["/mnt", "/srv/My Files", "/data"]`)
	if code, _, errw := runCtl("dropin", "--config", cfg2, "--dir", dir, "--check"); code != 1 || !strings.Contains(errw, "out of date") {
		t.Fatalf("stale drop-in not detected: %d %q", code, errw)
	}
}

func TestDropinWarnsAboutRootsItCannotMakeWritable(t *testing.T) {
	cfg := writeCfg(t, `["/mnt", "/home/alice/share"]`)
	code, _, errw := runCtl("dropin", "--config", cfg, "--print")
	if code != 0 || !strings.Contains(errw, "/home/alice/share will stay read-only") {
		t.Fatalf("%d %q", code, errw)
	}
}

func TestRootsWritableCheck(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "10-yubeos-roots.conf")
	if c := rootsWritableCheck([]string{"/mnt"}, path); c.level != "warn" || !strings.Contains(c.detail, "dropin --reload") {
		t.Fatalf("missing drop-in: %+v", c)
	}
	if err := os.WriteFile(path, []byte("[Service]\nReadWritePaths=-/mnt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := rootsWritableCheck([]string{"/mnt"}, path); c.level != "warn" { // header comment differs: the file is not ours
		t.Fatalf("hand-written file accepted as current: %+v", c)
	}
	cfg := writeCfg(t, `["/mnt"]`)
	if code, _, _ := runCtl("dropin", "--config", cfg, "--dir", d); code != 0 {
		t.Fatal("write failed")
	}
	if c := rootsWritableCheck([]string{"/mnt"}, path); c.level != "ok" {
		t.Fatalf("current drop-in: %+v", c)
	}
	if c := rootsWritableCheck([]string{"/home/x"}, path); c.level != "warn" || !strings.Contains(c.detail, "ProtectHome") {
		t.Fatalf("hidden root: %+v", c)
	}
}

func TestSambaIncludeCheck(t *testing.T) {
	d := t.TempDir()
	conf := filepath.Join(d, "smb.conf")
	if c := sambaIncludeCheck(conf, "/etc/samba/yubeos.conf"); c.level != "ok" || !strings.Contains(c.detail, "not installed") {
		t.Fatalf("no Samba: %+v", c)
	}
	_ = os.WriteFile(conf, []byte("[global]\n   workgroup = X\n"), 0o644)
	if c := sambaIncludeCheck(conf, "/etc/samba/yubeos.conf"); c.level != "warn" || !strings.Contains(c.detail, "yubeos-samba-include add") {
		t.Fatalf("missing include: %+v", c)
	}
	_ = os.WriteFile(conf, []byte("[global]\n  include=/etc/samba/other.conf\n\tinclude  =  /etc/samba/yubeos.conf \n"), 0o644)
	if c := sambaIncludeCheck(conf, "/etc/samba/yubeos.conf"); c.level != "ok" {
		t.Fatalf("include present: %+v", c)
	}
}
