#!/usr/bin/env bash
# Install Yubeos from a published release: verifies the checksum next to the .deb, then hands it to apt.
#
#   curl -fsSL https://github.com/serpis172/Yubeos/releases/latest/download/install.sh | sudo bash
#   sudo ./install.sh v1.0.0          # a specific release
#
# The package is unsigned (no apt repository yet, ROADMAP Item 13): this checks that the download is the file the
# release published, not that it was built by the maintainers. docs/RELEASE.md §6, docs/DEPLOYMENT.md.
set -euo pipefail

repo="${YUBEOS_REPO:-serpis172/Yubeos}"
tag="${1:-latest}"

if [[ $EUID -ne 0 ]]; then
  echo "install.sh: run as root (sudo)" >&2
  exit 1
fi
for tool in curl dpkg apt-get sha256sum; do
  command -v "$tool" >/dev/null 2>&1 || { echo "install.sh: $tool is required" >&2; exit 1; }
done

arch="$(dpkg --print-architecture)"
if [[ "$tag" == "latest" ]]; then
  base="https://github.com/${repo}/releases/latest/download"
else
  base="https://github.com/${repo}/releases/download/${tag}"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
echo "install.sh: fetching ${tag} for ${arch}"
curl -fsSL --proto '=https' --tlsv1.2 -o "$tmp/SHA256SUMS" "$base/SHA256SUMS"

# Only the package line is trusted for this check; the archive's other members (SBOM, install.sh) are not installed.
line="$(grep -E "  yubeos_[^ ]+_${arch}\\.deb$" "$tmp/SHA256SUMS" || true)"
if [[ -z "$line" ]]; then
  echo "install.sh: no yubeos .deb for ${arch} in ${tag}" >&2
  exit 1
fi
deb="${line##* }"
curl -fsSL --proto '=https' --tlsv1.2 -o "$tmp/$deb" "$base/$deb"
( cd "$tmp" && printf '%s\n' "$line" | sha256sum -c --strict - )

echo "install.sh: installing $deb"
DEBIAN_FRONTEND=noninteractive apt-get install -y "$tmp/$deb"
echo "install.sh: done — systemctl status yubeosd, then open https://<host>:8443"
