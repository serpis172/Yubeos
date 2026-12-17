#!/usr/bin/env bash
# Build the signed Yubeos apt repository from release .deb files (docs/ROADMAP.md Item 13 / A-04).
#
#   packaging/apt/publish.sh dist/yubeos_*.deb
#
# It writes a `stable/main` repository (pool/ + dists/) under $APT_OUT (default dist/apt) with Packages,
# Packages.gz, Release, Release.gpg and InRelease, signed with the key in $APT_GPG_PRIVATE_KEY (or an already
# imported key named by $APT_GPG_KEY). apt-ftparchive is used when installed; otherwise dpkg-scanpackages builds the
# Packages file, so the repository can be tested locally and in CI without apt-utils.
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
command -v gpg >/dev/null 2>&1 || { echo "gpg is required to sign the repository" >&2; exit 2; }
command -v dpkg-deb >/dev/null 2>&1 || { echo "dpkg-deb (package dpkg) is required" >&2; exit 2; }
if ! command -v apt-ftparchive >/dev/null 2>&1 && ! command -v dpkg-scanpackages >/dev/null 2>&1; then
  echo "apt-ftparchive (apt-utils) or dpkg-scanpackages (dpkg-dev) is required" >&2
  exit 2
fi

if [ -n "${APT_GPG_PRIVATE_KEY:-}" ]; then
  GNUPGHOME=$(mktemp -d)
  export GNUPGHOME
  trap 'rm -rf "$GNUPGHOME"' EXIT
  printf '%s\n' "$APT_GPG_PRIVATE_KEY" | gpg --batch --import >/dev/null 2>&1
  if [ -z "$key" ]; then
    key=$(gpg --batch --with-colons --list-secret-keys | awk -F: '/^sec:/{print $5; exit}')
  fi
fi
if [ -z "$key" ]; then
  echo "the repository must be signed: set APT_GPG_PRIVATE_KEY (or import the release key and set APT_GPG_KEY)" >&2
  exit 3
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
  if command -v apt-ftparchive >/dev/null 2>&1; then
    apt-ftparchive packages pool/main > "dists/$suite/main/binary-$arch/Packages"
  else
    dpkg-scanpackages --arch "$arch" pool/main /dev/null > "dists/$suite/main/binary-$arch/Packages"
  fi
  gzip -9 -c "dists/$suite/main/binary-$arch/Packages" > "dists/$suite/main/binary-$arch/Packages.gz"
done

if command -v apt-ftparchive >/dev/null 2>&1; then
  apt-ftparchive \
    -o "APT::FTPArchive::Release::Origin=$origin" \
    -o "APT::FTPArchive::Release::Label=$origin" \
    -o "APT::FTPArchive::Release::Suite=$suite" \
    -o "APT::FTPArchive::Release::Codename=$suite" \
    -o "APT::FTPArchive::Release::Components=main" \
    -o "APT::FTPArchive::Release::Architectures=${archs[*]}" \
    release "dists/$suite" > "dists/$suite/Release"
else
  {
    echo "Origin: $origin"
    echo "Label: $origin"
    echo "Suite: $suite"
    echo "Codename: $suite"
    echo "Date: $(LC_ALL=C date -u '+%a, %d %b %Y %H:%M:%S UTC')"
    echo "Architectures: ${archs[*]}"
    echo "Components: main"
    echo "MD5Sum:"
    for arch in "${archs[@]}"; do
      for f in "main/binary-$arch/Packages" "main/binary-$arch/Packages.gz"; do
        printf ' %s %s %s\n' "$(md5sum "dists/$suite/$f" | cut -d' ' -f1)" "$(stat -c %s "dists/$suite/$f")" "$f"
      done
    done
    echo "SHA256:"
    for arch in "${archs[@]}"; do
      for f in "main/binary-$arch/Packages" "main/binary-$arch/Packages.gz"; do
        printf ' %s %s %s\n' "$(sha256sum "dists/$suite/$f" | cut -d' ' -f1)" "$(stat -c %s "dists/$suite/$f")" "$f"
      done
    done
  } > "dists/$suite/Release"
fi

sign=(--batch --yes --pinentry-mode loopback --local-user "$key")
if [ -n "${APT_GPG_PASSPHRASE:-}" ]; then
  sign+=(--passphrase "$APT_GPG_PASSPHRASE")
fi
gpg "${sign[@]}" --armor --detach-sign -o "dists/$suite/Release.gpg" "dists/$suite/Release"
gpg "${sign[@]}" --clearsign -o "dists/$suite/InRelease" "dists/$suite/Release"
echo "signed apt repository for ${archs[*]} in $out"
