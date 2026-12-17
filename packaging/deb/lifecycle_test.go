// Package deb holds tests for the maintainer scripts and the package layout. They need no root: they pin the
// decisions a clean install on Ubuntu 24.04 / Debian 13 depends on, because this build machine has no systemd and
// no AppArmor to run the real install/upgrade/purge cycle (TD-044).
package deb

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The unit starts the daemon from ExecStart; the package must put the binary at that exact path. Installing it under
// /usr/sbin while the unit says /usr/bin is a clean install that fails with 203/EXEC.
func TestDaemonBinaryLandsWhereTheUnitStartsIt(t *testing.T) {
	unit := readRepoFile(t, "packaging/systemd/yubeosd.service")
	m := regexp.MustCompile(`(?m)^ExecStart=(\S+)`).FindStringSubmatch(unit)
	if m == nil {
		t.Fatal("yubeosd.service has no ExecStart")
	}
	want := m[1]

	script := readRepoFile(t, "scripts/build-deb.sh")
	dst := regexp.MustCompile(`install -m 0755 "\$out/yubeosd" "\$stage([^"]+)"`).FindStringSubmatch(script)
	if dst == nil {
		t.Fatal("build-deb.sh does not install yubeosd")
	}
	if got := dst[1]; got != want {
		t.Fatalf("unit starts %s but the package installs %s", want, got)
	}
	if strings.Contains(script, "$stage/usr/sbin") {
		t.Error("build-deb.sh still stages a binary under /usr/sbin")
	}
}

func postinstScript(t *testing.T) string {
	t.Helper()
	script := readRepoFile(t, "scripts/build-deb.sh")
	m := regexp.MustCompile(`(?s)cat > "\$stage/DEBIAN/postinst" <<'EOF'\n(.*?)\nEOF\n`).FindStringSubmatch(script)
	if m == nil {
		t.Fatal("postinst heredoc not found in build-deb.sh")
	}
	return m[1]
}

// yubeosd runs as the yubeos user. dpkg unpacks the conffile root:root, so postinst has to give the group read access
// or the daemon exits on start.
func TestConfigIsReadableByTheDaemonUser(t *testing.T) {
	script := readRepoFile(t, "scripts/build-deb.sh")
	for _, want := range []string{
		`install -m 0640 packaging/config/config.example.yaml "$stage/etc/yubeos/config.yaml"`,
		"chown root:yubeos /etc/yubeos/config.yaml",
		"chmod 0640 /etc/yubeos/config.yaml",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("build-deb.sh is missing %q", want)
		}
	}
	postinst := postinstScript(t)
	for _, want := range []string{
		"chown root:yubeos /etc/yubeos/config.yaml",
		"chmod 0640 /etc/yubeos/config.yaml",
	} {
		if !strings.Contains(postinst, want) {
			t.Errorf("postinst is missing %q", want)
		}
	}
}

// An upgrade from a package older than ADR-0015 stage 3 must not leave yubeosd writable under the roots.
func TestPostinstRemovesTheOldDaemonDropIn(t *testing.T) {
	if !strings.Contains(postinstScript(t), "rm -f /etc/systemd/system/yubeosd.service.d/10-yubeos-roots.conf") {
		t.Error("postinst does not remove the stale yubeosd drop-in")
	}
}

// yubeos-priv looks for the file worker next to its own binary; a package without it breaks every /files request, and
// the helper's profile must transition into the worker's profile or AppArmor denies the exec.
func TestFileWorkerIsPackagedNextToTheHelper(t *testing.T) {
	script := readRepoFile(t, "scripts/build-deb.sh")
	for _, want := range []string{
		"yubeosctl yubeos-fsworker; do",
		`install -m 0755 "$out/yubeos-fsworker" "$stage/usr/libexec/yubeos/yubeos-fsworker"`,
		"packaging/apparmor/usr.libexec.yubeos.yubeos-fsworker",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("build-deb.sh is missing %q", want)
		}
	}
	profile := readRepoFile(t, "packaging/apparmor/usr.libexec.yubeos.yubeos-priv")
	if !strings.Contains(profile, "/usr/libexec/yubeos/yubeos-fsworker px,") {
		t.Error("yubeos-priv does not transition into the worker's profile")
	}
}

// yubeos-priv runs zpool/zfs, which open /dev/zfs; a private /dev hides that node. The three capabilities below have
// no caller in the helper or in an allow-listed tool and were removed in the 2026-12-10 hardening pass.
func TestPrivUnitKeepsTheHardwareItManages(t *testing.T) {
	var unit strings.Builder
	for _, line := range strings.Split(readRepoFile(t, "packaging/systemd/yubeos-priv.service"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue // the comments name the removed settings on purpose
		}
		unit.WriteString(line)
		unit.WriteString("\n")
	}
	if strings.Contains(unit.String(), "PrivateDevices=yes") {
		t.Error("PrivateDevices=yes hides /dev/zfs from the helper")
	}
	for _, capability := range []string{"CAP_MKNOD", "CAP_SYS_PTRACE", "CAP_SYS_RESOURCE"} {
		if strings.Contains(unit.String(), capability) {
			t.Errorf("yubeos-priv keeps %s but no code path uses it", capability)
		}
	}
}

// Every tool the helper runs needs its own AppArmor rule: a missing one is a denial on a real host, not a fallback.
func TestPrivProfileCoversTheAllowListedTools(t *testing.T) {
	profile := readRepoFile(t, "packaging/apparmor/usr.libexec.yubeos.yubeos-priv")
	for _, want := range []string{
		"/dev/zfs rw,",
		"/dev/disk/** rw,",
		"/usr/libexec/docker/cli-plugins/** ix,",
		"/var/lib/nfs/** rw,",
		"/proc/fs/nfsd/** rw,",
		"/run/log/journal/** r,",
		"/var/log/journal/** r,",
	} {
		if !strings.Contains(profile, want) {
			t.Errorf("yubeos-priv profile is missing %q", want)
		}
	}
}

// The account service denies the same syscall groups as the helper: nothing here sets the clock, loads modules,
// does raw I/O or swaps.
func TestUserdUnitUsesTheSharedDenyList(t *testing.T) {
	unit := readRepoFile(t, "packaging/systemd/yubeos-userd.service")
	if !strings.Contains(unit, "SystemCallFilter=~@clock @debug @module @raw-io @reboot @swap @obsolete") {
		t.Error("yubeos-userd is missing the shared syscall deny list")
	}
}

// useradd reads /etc/shells to validate the shell; the account service's profile must allow it.
func TestUserdProfileCoversUseraddInputs(t *testing.T) {
	profile := readRepoFile(t, "packaging/apparmor/usr.libexec.yubeos.yubeos-userd")
	if !strings.Contains(profile, "/etc/shells r,") {
		t.Error("yubeos-userd profile is missing /etc/shells")
	}
}

// A purge has to undo the state the package created outside its own file list: enable symlinks, loaded AppArmor
// profiles and the two data directories. /var/lib/yubeos-userd is kept on purpose (real accounts' homes).
func TestPurgeUndoesWhatThePackageCreated(t *testing.T) {
	script := readRepoFile(t, "scripts/build-deb.sh")
	for _, want := range []string{
		"systemctl disable yubeosd.service yubeos-priv.service yubeos-userd.service",
		`apparmor_parser -R "$p"`,
		"rm -rf /var/lib/yubeos /var/lib/yubeos-priv",
		"rm -f /etc/samba/yubeos.conf /etc/exports.d/yubeos.exports",
		"rm -f /etc/systemd/system/yubeos-priv.service.d/10-yubeos-roots.conf",
		"rmdir /etc/yubeos",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("build-deb.sh is missing %q", want)
		}
	}
	if strings.Contains(script, "rm -rf /var/lib/yubeos-userd") {
		t.Error("purge must keep /var/lib/yubeos-userd")
	}
}

func maintainerScript(t *testing.T, name string) string {
	t.Helper()
	script := readRepoFile(t, "scripts/build-deb.sh")
	pattern := regexp.MustCompile(`(?s)cat > "\$stage/DEBIAN/` + regexp.QuoteMeta(name) + `" <<'EOF'\n(.*?)\nEOF\n`)
	m := pattern.FindStringSubmatch(script)
	if m == nil {
		t.Fatalf("%s heredoc not found in build-deb.sh", name)
	}
	return m[1]
}

// Rolling back means installing the previous .deb and restoring the database copy preinst saved before dpkg unpacked
// the new version. Only an upgrade touches it; a fresh install has no database yet.
func TestPreinstSavesTheDatabaseBeforeUpgrade(t *testing.T) {
	preinst := maintainerScript(t, "preinst")
	for _, want := range []string{
		`"$1" = "upgrade"`,
		`[ -f /var/lib/yubeos/yubeos.db ]`,
		`backup="/var/lib/yubeos/yubeos.db.pre-upgrade-${2:-unknown}"`,
		`cp -p /var/lib/yubeos/yubeos.db "$backup"`,
		`cp -p /var/lib/yubeos/yubeos.db-wal "$backup-wal"`,
		`cp -p /var/lib/yubeos/yubeos.db-shm "$backup-shm"`,
	} {
		if !strings.Contains(preinst, want) {
			t.Errorf("preinst is missing %q", want)
		}
	}
	if strings.Contains(preinst, "rm ") {
		t.Error("preinst must not delete anything before the new package is unpacked")
	}
}

// Removing the package must undo the allow-listed include in smb.conf while the helper still exists; an upgrade must
// leave the include line in place, because Samba keeps reading the generated shares across the upgrade.
func TestPrermDetachesSambaIncludeOnlyOnRemoval(t *testing.T) {
	prerm := maintainerScript(t, "prerm")
	removeAt := strings.Index(prerm, `if [ "$1" = "remove" ]; then`)
	sambaAt := strings.Index(prerm, "/usr/libexec/yubeos/yubeos-samba-include remove")
	if removeAt < 0 || sambaAt < removeAt {
		t.Errorf("prerm does not call yubeos-samba-include remove inside the remove branch")
	}
	upgradeAt := strings.Index(prerm, `if [ "$1" = "remove" ] || [ "$1" = "upgrade" ]; then`)
	if upgradeAt < 0 || sambaAt < upgradeAt {
		t.Error("prerm must stop the services on remove/upgrade before touching Samba")
	}
	postinst := maintainerScript(t, "postinst")
	if !strings.Contains(postinst, "/usr/libexec/yubeos/yubeos-samba-include add") {
		t.Error("postinst does not restore the Samba include")
	}
}
