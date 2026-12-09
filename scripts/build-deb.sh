#!/usr/bin/env bash
# Builds the .deb from the binaries in dist/ and the files under packaging/.
# Usage: scripts/build-deb.sh [--skip-build]   (or `make deb`)
# Environment: VERSION (default: git describe), ARCH (default: amd64), OUT (default: dist).
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

skip_build=0
[[ "${1:-}" == "--skip-build" ]] && skip_build=1

version=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo 0.0.0)}
version=${version#v}
# Debian versions allow ~ for pre-releases and + for build metadata; drop anything else (e.g. "-dirty").
version=$(printf '%s' "$version" | sed -e 's/-dirty$/+dirty/' -e 's/[^A-Za-z0-9.+~]/./g')
# Debian requires a leading digit: untagged builds become 0.0.0+<describe>.
[[ "$version" =~ ^[0-9] ]] || version="0.0.0+$version"
arch=${ARCH:-amd64}
out=${OUT:-$root/dist}
pkg=yubeos
stage="$out/deb/${pkg}_${version}_${arch}"

command -v dpkg-deb >/dev/null || { echo "build-deb: dpkg-deb not found (apt install dpkg-dev)" >&2; exit 1; }

if [[ $skip_build -eq 0 ]]; then
  make --no-print-directory build
fi
for bin in yubeosd yubeos-priv yubeos-userd yubeosctl; do
  [[ -x "$out/$bin" ]] || { echo "build-deb: $out/$bin missing; run make build" >&2; exit 1; }
done

rm -rf "$out/deb"
install -d "$stage/DEBIAN" \
  "$stage/usr/sbin" "$stage/usr/bin" "$stage/usr/libexec/yubeos" \
  "$stage/usr/lib/systemd/system" "$stage/usr/lib/sysusers.d" "$stage/usr/lib/tmpfiles.d" \
  "$stage/etc/yubeos" "$stage/etc/apparmor.d" \
  "$stage/usr/share/doc/$pkg"

install -m 0755 "$out/yubeosd" "$stage/usr/sbin/yubeosd"
install -m 0755 "$out/yubeosctl" "$stage/usr/bin/yubeosctl"
install -m 0755 "$out/yubeos-priv" "$stage/usr/libexec/yubeos/yubeos-priv"
install -m 0755 "$out/yubeos-userd" "$stage/usr/libexec/yubeos/yubeos-userd"
install -m 0755 packaging/deb/yubeos-samba-include "$stage/usr/libexec/yubeos/yubeos-samba-include"
install -m 0644 packaging/systemd/yubeosd.service packaging/systemd/yubeos-priv.service \
  packaging/systemd/yubeos-userd.service "$stage/usr/lib/systemd/system/"
install -m 0644 packaging/sysusers.d/yubeos.conf "$stage/usr/lib/sysusers.d/yubeos.conf"
install -m 0644 packaging/tmpfiles.d/yubeos.conf "$stage/usr/lib/tmpfiles.d/yubeos.conf"
install -m 0640 packaging/config/config.example.yaml "$stage/etc/yubeos/config.yaml"
install -m 0644 packaging/apparmor/usr.libexec.yubeos.yubeos-priv "$stage/etc/apparmor.d/usr.libexec.yubeos.yubeos-priv"
install -m 0644 packaging/apparmor/usr.libexec.yubeos.yubeos-userd "$stage/etc/apparmor.d/usr.libexec.yubeos.yubeos-userd"
install -m 0644 packaging/deb/copyright "$stage/usr/share/doc/$pkg/copyright"
gzip -9c CHANGELOG.md > "$stage/usr/share/doc/$pkg/changelog.gz"
chmod 0644 "$stage/usr/share/doc/$pkg/changelog.gz"

cat > "$stage/DEBIAN/control" <<EOF
Package: $pkg
Version: $version
Architecture: $arch
Maintainer: Yubeos maintainers <maintainers@yubeos.invalid>
Section: admin
Priority: optional
Depends: libc6 (>= 2.36), ca-certificates
Recommends: zfsutils-linux, samba, nfs-kernel-server, docker.io | docker-ce
Suggests: smartmontools, apparmor, fail2ban
Installed-Size: $(du -sk "$stage/usr" | cut -f1)
Homepage: https://github.com/serpis172/Yubeos
Description: web-managed homelab and NAS control plane
 Yubeos turns a stock Ubuntu Server or Debian install into a managed
 home server: dashboard, file explorer, ZFS disk manager, SMB/NFS sharing,
 browser terminal, container add-ons and ranked repository/paper feeds.
 .
 The web daemon runs unprivileged; root actions go through a small typed
 helper (yubeos-priv) with an allow-listed method registry.
EOF

cat > "$stage/DEBIAN/conffiles" <<'EOF'
/etc/yubeos/config.yaml
EOF

cat > "$stage/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e
if [ "$1" = "configure" ]; then
  systemd-sysusers /usr/lib/sysusers.d/yubeos.conf >/dev/null 2>&1 || true
  systemd-tmpfiles --create /usr/lib/tmpfiles.d/yubeos.conf >/dev/null 2>&1 || true
  if command -v apparmor_parser >/dev/null 2>&1; then
    for p in /etc/apparmor.d/usr.libexec.yubeos.yubeos-priv /etc/apparmor.d/usr.libexec.yubeos.yubeos-userd; do
      [ -f "$p" ] || continue
      apparmor_parser -r "$p" || \
        echo "yubeos: AppArmor profile $p not loaded; check 'dmesg' (the service still runs confined by systemd)" >&2
    done
  fi
  # The per-user file worker (started by yubeos-priv, ProtectSystem=strict) needs files.roots in its ReadWritePaths= or
  # every upload and extraction fails with EROFS.
  if ! /usr/bin/yubeosctl dropin >/dev/null 2>&1; then
    echo "yubeos: could not write the files.roots drop-in; fix /etc/yubeos/config.yaml, then run: sudo yubeosctl dropin --reload" >&2
  fi
  # Samba only reads the shares Yubeos generates if smb.conf includes them (no-op when Samba is not installed).
  /usr/libexec/yubeos/yubeos-samba-include add || echo "yubeos: could not add the include line to /etc/samba/smb.conf; run: sudo /usr/libexec/yubeos/yubeos-samba-include add" >&2
  systemctl daemon-reload || true
  systemctl enable --now yubeos-userd.service yubeos-priv.service yubeosd.service || true
fi
exit 0
EOF

cat > "$stage/DEBIAN/prerm" <<'EOF'
#!/bin/sh
set -e
if [ "$1" = "remove" ] || [ "$1" = "upgrade" ]; then
  systemctl stop yubeosd.service yubeos-priv.service yubeos-userd.service 2>/dev/null || true
fi
if [ "$1" = "remove" ]; then
  # undo our edit of smb.conf while the helper still exists (not on upgrade: the line must stay)
  /usr/libexec/yubeos/yubeos-samba-include remove 2>/dev/null || true
fi
exit 0
EOF

cat > "$stage/DEBIAN/postrm" <<'EOF'
#!/bin/sh
set -e
if [ "$1" = "remove" ] || [ "$1" = "purge" ]; then
  rm -f /etc/systemd/system/yubeos-priv.service.d/10-yubeos-roots.conf
  rmdir /etc/systemd/system/yubeos-priv.service.d 2>/dev/null || true
  # The drop-in lived under yubeosd.service.d before ADR-0015 stage 3: remove a leftover from an older install.
  rm -f /etc/systemd/system/yubeosd.service.d/10-yubeos-roots.conf
  rmdir /etc/systemd/system/yubeosd.service.d 2>/dev/null || true
fi
if [ "$1" = "purge" ]; then
  rm -rf /var/lib/yubeos /var/lib/yubeos-priv
  # /var/lib/yubeos-userd is kept on purpose: it holds the home directories of the Linux accounts the page created.
  # Remove it (and the accounts with `userdel`) by hand if you want them gone.
fi
systemctl daemon-reload 2>/dev/null || true
exit 0
EOF
chmod 0755 "$stage/DEBIAN/postinst" "$stage/DEBIAN/prerm" "$stage/DEBIAN/postrm"

# Deterministic output: fixed mtimes and no owner leakage from the build user.
find "$stage" -exec touch -h -d "@${SOURCE_DATE_EPOCH:-0}" {} +
dpkg-deb --root-owner-group -Zxz --build "$stage" "$out/${pkg}_${version}_${arch}.deb"
echo "build-deb: wrote $out/${pkg}_${version}_${arch}.deb"
