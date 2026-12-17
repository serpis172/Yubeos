# Yubeos apt repository

`publish.sh` turns the `.deb` files of a release into a signed `stable/main` apt repository:

```
pool/main/yubeos_<version>_<arch>.deb
dists/stable/Release
dists/stable/Release.gpg
dists/stable/InRelease
dists/stable/main/binary-<arch>/Packages{,.gz}
```

## Publish a release

On a machine with `apt-utils` (`apt-ftparchive`; when it is missing the script falls back to `dpkg-scanpackages`),
`dpkg`, `gpg` and the release signing key:

```sh
gh release download v1.0.0 --pattern 'yubeos_*.deb' -D dist
export APT_GPG_PRIVATE_KEY="$(cat release-key.asc)"   # or import the key and set APT_GPG_KEY=<fingerprint>
packaging/apt/publish.sh dist/yubeos_*.deb            # writes dist/apt
rsync -a --delete dist/apt/ server:/srv/yubeos-apt/
```

The signature is required: without a key or a key id the script exits before writing metadata. `Release` carries
MD5, SHA256 checksums and sizes for `Packages` and `Packages.gz`, and both `Release.gpg` (detached) and `InRelease`
(clearsigned) are written. Export the public key as `<host>/yubeos-archive-keyring.gpg` and tell users to check its
fingerprint with `gpg --show-keys` before trusting it. The repository host serves `dist/apt` as is (any static file
server). Clients add:

```sh
curl -fsSL https://<host>/yubeos-archive-keyring.gpg -o /usr/share/keyrings/yubeos-archive-keyring.gpg
echo 'deb [signed-by=/usr/share/keyrings/yubeos-archive-keyring.gpg] https://<host> stable main' \
  | sudo tee /etc/apt/sources.list.d/yubeos.list
```

`yubeos.list` is the same line with a placeholder host, for the install docs.

## Test locally

`go test ./packaging/apt` (`publish_test.go`) builds a throwaway `.deb`, generates a temporary GPG key, runs
`publish.sh` and checks the repository files and signatures; a second case checks that a missing key fails.

## What is not verified

- There is no published host and no `apt-get update` / install run against this repository here; the script and its
  output are checked locally by `publish_test.go` only.
- The acceptance criteria of [ROADMAP Item 13](../../docs/ROADMAP.md) — clean install **and** upgrade from the
  previous release on Ubuntu 24.04 and Debian 13, then rollback to the database copy `preinst` saved — need the VM lab.
- Nothing runs `publish.sh` automatically yet: the release workflow builds and attaches the `.deb`, the SBOM,
  `SHA256SUMS` and `install.sh`; adding the repository step is deliberate, after the host and the key exist.
