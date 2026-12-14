#!/usr/bin/env bash
# Install, upgrade and purge the .deb on a throwaway host (docs/TESTING.md §6, TD-044).
# Called by test/lab/run-linux.sh when LAB_PACKAGE=1. It changes the host on purpose: it creates the yubeos users,
# installs the units, then removes the package again. Never run it on a machine whose packages matter.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1

deb=$(ls -1 dist/yubeos_*_*.deb 2>/dev/null | head -1)
[ -n "$deb" ] || { echo "no dist/yubeos_*_*.deb: run make deb first" >&2; exit 1; }
version=$(dpkg-deb -f "$deb" Version)

fail() { echo "FAIL: $*" >&2; exit 1; }

echo "== install $deb ($version)"
apt-get install -y "./$deb" || fail "install failed"
systemctl is-enabled yubeosd >/dev/null || fail "yubeosd unit is not enabled after install"
systemctl start yubeosd || fail "yubeosd did not start"
sleep 2
systemctl is-active --quiet yubeosd || { journalctl -u yubeosd --no-pager -n 50; fail "yubeosd is not active"; }
[ "$(stat -c %U /usr/libexec/yubeos/yubeos-priv 2>/dev/null)" = root ] || fail "yubeos-priv is not owned by root"
[ "$(stat -c %a /usr/libexec/yubeos/yubeos-priv 2>/dev/null)" = 755 ] || fail "yubeos-priv is not 0755"
aa-status 2>/dev/null | grep -q yubeos || echo "note: no AppArmor profile loaded for yubeos"
yubeosctl doctor || echo "note: doctor reported a finding (see above)"

echo "== reinstall over itself (upgrade path)"
apt-get install -y --reinstall "./$deb" || fail "reinstall failed"
systemctl restart yubeosd && sleep 2
systemctl is-active --quiet yubeosd || fail "yubeosd is not active after reinstall"

echo "== purge"
apt-get purge -y yubeos || fail "purge failed"
systemctl is-active --quiet yubeosd && fail "yubeosd still runs after purge"
[ -e /etc/yubeos/yubeos.json ] && echo "note: /etc/yubeos/yubeos.json kept (conffile), remove it by hand if not wanted"
[ -e /etc/apparmor.d/yubeos ] && fail "AppArmor profile left behind after purge"
echo "deb lifecycle: OK"
