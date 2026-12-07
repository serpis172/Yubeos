#!/usr/bin/env bash
# Build the signed Yubeos apt repository from release .deb files (docs/ROADMAP.md Item 13).
#
#   packaging/apt/publish.sh dist/yubeos_*.deb
#
# It writes a `stable/main` repository (pool/ + dists/) under $APT_OUT (default dist/apt) with Packages,
# Packages.gz, Release, Release.gpg and InRelease, signed with the key in $APT_GPG_PRIVATE_KEY (or an already
# imported key named by $APT_GPG_KEY). Nothing here is verified against a real apt client in this build
# environment: packaging/apt/README.md says what the VM lab still has to check.
set -euo pipefail

out=${APT_OUT:-dist/apt}
suite=${APT_SUITE:-stable}
origin=${APT_ORIGIN:-Yubeos}
key=${APT_GPG_KEY:-}
debs=("$@")

if [ ${#debs[@]} -eq 0 ]; then
  echo "usage: $0 <yubeos_*.deb>..." >&2
  exit 2
fi
command -v apt-ftparchive >/dev/null 2>&1 || { echo "apt-ftparchive (package apt-utils) is required" >&2; exit 2; }
command -v dpkg-deb >/dev/null 2>&1 || { echo "dpkg-deb (package dpkg) is required" >&2; exit 2; }

if [ -n "${APT_GPG_PRIVATE_KEY:-}" ]; then
  GNUPGHOME=$(mktemp -d)
  export GNUPGHOME
  trap 'rm -rf "$GNUPGHOME"' EXIT
  printf '%s\n' "$APT_GPG_PRIVATE_KEY" | gpg --batch --import >/dev/null 2>&1
  if [ -z "$key" ]; then
    key=$(gpg --batch --with-colons --list-secret-keys | awk -F: '/^sec:/{print $5; exit}')
  fi
fi

rm -rf "$out/pool" "$out/dists"
mkdir -p "$out/pool/main"
archs=()
for deb in "${debs[@]}"; do
  cp "$deb" "$out/pool/main/"
  arch=$(dpkg-deb -f "$deb" Architecture)
  arch=${arch:-amd64}
  case " ${archs[*]-} " in *" $arch "*) ;; *) archs+=("$arch") ;; esac
done

cd "$out"
for arch in "${archs[@]}"; do
  mkdir -p "dists/$suite/main/binary-$arch"
  apt-ftparchive packages pool/main > "dists/$suite/main/binary-$arch/Packages"
  gzip -9 -c "dists/$suite/main/binary-$arch/Packages" > "dists/$suite/main/binary-$arch/Packages.gz"
done

apt-ftparchive \
  -o "APT::FTPArchive::Release::Origin=$origin" \
  -o "APT::FTPArchive::Release::Label=$origin" \
  -o "APT::FTPArchive::Release::Suite=$suite" \
  -o "APT::FTPArchive::Release::Codename=$suite" \
  -o "APT::FTPArchive::Release::Components=main" \
  -o "APT::FTPArchive::Release::Architectures=${archs[*]}" \
  release "dists/$suite" > "dists/$suite/Release"

if [ -z "$key" ]; then
  echo "the repository is unsigned: set APT_GPG_PRIVATE_KEY (or import the release key) to sign it" >&2
  exit 3
fi

sign=(--batch --yes --pinentry-mode loopback --local-user "$key")
if [ -n "${APT_GPG_PASSPHRASE:-}" ]; then
  sign+=(--passphrase "$APT_GPG_PASSPHRASE")
fi
gpg "${sign[@]}" --armor --detach-sign -o "dists/$suite/Release.gpg" "dists/$suite/Release"
gpg "${sign[@]}" --clearsign -o "dists/$suite/InRelease" "dists/$suite/Release"
echo "signed apt repository for ${archs[*]} in $out"
