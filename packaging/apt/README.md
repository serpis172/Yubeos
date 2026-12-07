# Yubeos apt repository (scaffolding)

`publish.sh` turns the `.deb` files of a release into a `stable/main` apt repository:

```
pool/main/yubeos_<version>_<arch>.deb
dists/stable/Release{,.gpg}
dists/stable/InRelease
dists/stable/main/binary-<arch>/Packages{,.gz}
```

## Publish a release

On a machine with `apt-utils` (for `apt-ftparchive`), `dpkg` and the release signing key:

```sh
gh release download v1.0.0 --pattern 'yubeos_*.deb' -D dist
export APT_GPG_PRIVATE_KEY="$(cat release-key.asc)"   # or import the key and set APT_GPG_KEY=<fingerprint>
packaging/apt/publish.sh dist/yubeos_*.deb            # writes dist/apt
rsync -a --delete dist/apt/ server:/srv/yubeos-apt/
```

The repository host serves `dist/apt` as is (any static file server). Clients add:

```sh
curl -fsSL https://<host>/yubeos-archive-keyring.gpg -o /usr/share/keyrings/yubeos-archive-keyring.gpg
echo 'deb [signed-by=/usr/share/keyrings/yubeos-archive-keyring.gpg] https://<host> stable main' \
  | sudo tee /etc/apt/sources.list.d/yubeos.list
```

`yubeos.list` is the same line with a placeholder host, for the install docs.

## What is not verified

- The script has only been syntax-checked here (`bash -n`) and run without signing: there is no published
  host, no `apt-ftparchive` output compared against a real `apt-get update`, and no upgrade/rollback cycle.
- The acceptance criteria of [ROADMAP Item 13](../../docs/ROADMAP.md) — clean install **and** upgrade from the
  previous release on Ubuntu 24.04 and Debian 13, then rollback to the matching database — need the VM lab.
- Nothing runs `publish.sh` automatically yet: the release workflow builds and attaches the `.deb`, the SBOM,
  `SHA256SUMS` and `install.sh`; adding the repository step is deliberate, after the host and the key exist.
