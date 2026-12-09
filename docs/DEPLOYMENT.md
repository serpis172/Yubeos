# Deployment and Operations

## 1. Distribution model ([ADR-0009](adr/0009-distribution.md))

Yubeos is a **layer** installed on a stock **Ubuntu Server 24.04 LTS** (or Debian 13) via an apt repository / `.deb`. An appliance ISO (`live-build`) is a post-1.0 option. Rationale: smaller attack surface to maintain, users keep standard OS updates, drivers (NVIDIA, ZFS) come from the distro.

## 2. What the package installs

| Path | Content |
|---|---|
| `/usr/bin/yubeosd`, `/usr/libexec/yubeos/yubeos-priv`, `/usr/libexec/yubeos/yubeos-userd`, `/usr/bin/yubeosctl` | binaries (static, `CGO_ENABLED=0`) |
| `/lib/systemd/system/{yubeosd,yubeos-priv,yubeos-userd}.service` | units (there is no socket unit: each service creates its own socket) |
| `/etc/yubeos/config.yaml` | config (conffile; never overwritten without prompt) |
| `/var/lib/yubeos-priv/` | credential store, pepper and secret keys (root, `0700`) — **never** readable by `yubeosd` |
| `/etc/pam.d/yubeos` | planned PAM service; `auth.mode: pam` is not implemented (TD-037), so this file is not shipped |
| `/etc/fail2ban/filter.d/yubeos.conf`, `/etc/fail2ban/jail.d/yubeos.local` | fail2ban filter/jail on `yubeos-auth` log lines (installed if fail2ban present) |
| `/var/lib/yubeos/` | SQLite database, TLS material, add-on compose files (`0750 yubeos`) and the scheduled archives under `backups/`; the font store is not implemented |
| `/var/lib/yubeos-userd/homes/` | home directories of the Linux accounts created from Settings → Access (`0755` base, `0700` per account; `/home` is not writable inside the unit sandboxes) |
| `/run/yubeos/priv.sock`, `/run/yubeos-userd/users.sock` | RPC sockets (`0660 root:yubeos`) |
| `/etc/samba/yubeos.conf`, `/etc/exports.d/yubeos.exports` | managed share fragments (created on first share) |
| `/usr/share/yubeos/` | docs (theme presets are compiled into the web bundle; there is no catalogue public key) |

Packages `Depends:` on `zfsutils-linux`, `smartmontools`, `samba`, `nfs-kernel-server`, `docker-ce`/`docker.io` + `docker-compose-plugin` are `Recommends:` so a minimal install is possible; the UI reflects missing capabilities.

## 2.1 Services and accounts (Phase 1)

| Unit / file | Runs as | Purpose |
|---|---|---|
| `yubeos-priv.service` | root, reduced capability set (`CAP_CHOWN`, `CAP_DAC_OVERRIDE`, `CAP_FOWNER`, `CAP_KILL`, …), no network | credential store + typed privileged RPC on `/run/yubeos/priv.sock` (`0660 root:yubeos`) |
| `yubeos-userd.service` | root, `CAP_CHOWN`/`CAP_DAC_*`/`CAP_FOWNER`/`CAP_FSETID`/`CAP_SETUID`/`CAP_SETGID`, no network, `/etc` writable **only** in its namespace | the account service: `users.create`, `users.setrole` and `users.remove`, which run `useradd`/`usermod`/`userdel` for the accounts created in Settings → Access (`/run/yubeos-userd/users.sock`, `0660 root:yubeos`); it reads `auth.adminGroup`/`userGroup` from the configuration file |
| `yubeosd.service` | `yubeos` (system user, nologin), `CAP_NET_BIND_SERVICE` only | HTTPS API and web UI |
| `sysusers.d/yubeos.conf` | — | creates user `yubeos` and groups `yubeos-admin`, `yubeos-user` |
| `fail2ban/{filter.d/yubeos.conf,jail.d/yubeos.local}` | — | bans addresses that repeatedly fail logins (log line `yubeos-auth fail user=… ip=… reason=…`) |

Sources are under `packaging/`; they have **not yet been validated with `systemd-analyze`** (TD-022) — run
`systemd-analyze verify` and `systemd-analyze security yubeosd yubeos-priv yubeos-userd` after installing.

Manual install of a build (still the supported path in the lab; `make deb` produces a package but there is no repository yet). The File Explorer writes as the signed-in user, through a file worker that `yubeos-priv` starts, so it can only write under `files.roots` if those paths are in `ReadWritePaths=` of **`yubeos-priv.service`** (`ProtectSystem=strict` makes everything else read-only; `yubeosd` itself only reads inside a root). The `.deb` does this for you: its `postinst` runs `yubeosctl dropin`, which renders `/etc/systemd/system/yubeos-priv.service.d/10-yubeos-roots.conf` from `files.roots` and restarts the helper. After changing `files.roots`, or on a manual install, run `sudo yubeosctl dropin --reload`; `sudo yubeosctl doctor` warns when the drop-in is missing or stale, and lists every root without groups (`files.isolation`), because such a root is reachable by every account with a mapped Linux identity (an account that lives only in Yubeos sees it only through an access rule), and every group named in `files.roots` that `/etc/group` does not have (`files.groups`), because a typo there hides the root from everyone until the group exists; add `groups:` (and `mode: ro` where users should not write) to `files.roots` to isolate one. Roots under `/home`, `/root` or `/run/user` cannot be made writable this way (`ProtectHome=yes` hides them): keep shared data under `/mnt` or `/srv`. Pool create/scrub/destroy do not need this: they run through `yubeos-priv` (`storage.pool.*`), which owns `/dev/zfs` (see [storage §8](modules/storage.md#8-as-built-notes-phase-5)). SMB passwords are set from the Sharing page; the package only needs `/var/lib/samba`, which is already in `ReadWritePaths=` of the helper:

```bash
sudo systemd-sysusers packaging/sysusers.d/yubeos.conf
sudo install -m0755 dist/yubeosd dist/yubeosctl /usr/bin/ && sudo install -D -m0755 dist/yubeos-priv dist/yubeos-userd /usr/libexec/yubeos/
sudo install -m0644 packaging/systemd/*.service /etc/systemd/system/
sudo install -D -m0644 packaging/config/config.example.yaml /etc/yubeos/config.yaml
sudo install -D -m0644 packaging/apparmor/usr.libexec.yubeos.yubeos-priv packaging/apparmor/usr.libexec.yubeos.yubeos-userd /etc/apparmor.d/
sudo systemctl daemon-reload && sudo systemctl enable --now yubeos-userd yubeos-priv yubeosd
sudo usermod -aG yubeos-admin <your-linux-user>
sudo yubeosctl user add <your-linux-user> --admin        # prints the one-time setup link
sudo yubeosctl doctor
```

## 3. Install, first run, upgrade, rollback

`install.sh` is published with every tagged release and verifies the `.deb` against the release's `SHA256SUMS` before handing it to `apt`. There is **no apt repository yet** (ROADMAP Item 13), so `apt upgrade` does not see Yubeos: install the next release the same way, or with `dpkg -i`.

```bash
curl -fsSL https://github.com/serpis172/Yubeos/releases/latest/download/install.sh | sudo bash   # verifies SHA256SUMS
# or, once the apt repository exists: apt install yubeos
sudo yubeosctl doctor
sudo groupadd -f yubeos-admin && sudo usermod -aG yubeos-admin <your-user>
sudo yubeosctl user add <your-user> --admin       # prints the one-time setup link
```

- **First run:** generates TLS cert + keys, creates DBs, prints URL and certificate fingerprint. **No default password exists:** create the first admin with `sudo yubeosctl user add <linux-user> --admin`, which prints a one-time setup link (1 h, local origin only) where you choose a password and enrol a passkey/TOTP ([AUTHENTICATION §9](AUTHENTICATION.md#9-bootstrap-recovery-and-administration)).
- **Upgrade (planned):** `apt upgrade`; `preinst` backs up the DB; migrations run on start; if start fails, the previous binary and DB backup are restored. There is no `yubeosctl rollback` command and no upgrade path has been tested yet.
- **Uninstall:** `apt remove` leaves data; `apt purge` removes `/var/lib/yubeos` after confirmation. Pools, shares data and containers are **never** removed.

## 4. Network and ports

| Port | Service | Default |
|---|---|---|
| 443/tcp | Yubeos HTTPS | on (configurable; `8443` recommended if another reverse proxy owns 443). For remote access see [REMOTE-ACCESS](REMOTE-ACCESS.md) |
| 80/tcp | redirect to HTTPS | on |
| 445/139, 2049 | SMB / NFS (managed) | only when shares exist |
| 20000–29999 | add-on host ports | allocated per add-on, LAN only by default |

Exposure guidance: the recommended way to reach Yubeos from outside is a private overlay (Tailscale/WireGuard); tunnel and direct options are supported with enforced safety rules — read [REMOTE-ACCESS](REMOTE-ACCESS.md) before forwarding any port. Firewall: installer offers `ufw` rules for LAN subnets only and never opens a port to the internet by itself.

## 5. Operations

- **Logs:** journald (`yubeosd`, `yubeos-priv`, `yubeos-audit`).
- **Backup:** `sudo yubeosctl backup --out /root/yubeos-$(date -u +%F).tar.gz` exports the daemon database (`VACUUM INTO`, safe while the daemon runs) and `/etc/yubeos/config.yaml`, with a `manifest.json` holding the format, app and schema version and one sha256 per member. It deliberately does **not** contain the credential store (`/var/lib/yubeos-priv`), file data or add-on volumes: copy those separately, or keep the helper state on the backup disk. ZFS data is protected by snapshots/replication, not by Yubeos.
- **From the page:** Settings → System → Backup downloads the same archive (`GET /system/export`, administrators only). Restoring stays a CLI operation: `sudo systemctl stop yubeosd`, then `sudo yubeosctl restore /root/yubeos-2026-12-06.tar.gz`. The archive is validated in a staging directory (format, allow-list, checksums, `PRAGMA integrity_check`, schema not newer than the binary) before anything is replaced, and the current database is always kept as `yubeos.db.pre-restore-<timestamp>.bak`. The archived configuration is written next to the live one (`config.yaml.from-backup-<timestamp>`) unless `--restore-config` is passed. Start the daemon afterwards. The HTTP endpoints and the Settings page for this are still open (ROADMAP Item 8).
- **Monitoring:** `/healthz` is the only health endpoint; there is no Prometheus `/metrics` endpoint (the `/api/v1/metrics/*` routes are the dashboard's JSON API).
- **Certificates:** the daemon re-checks every 6 h and on `SIGHUP`: self-signed certificates are regenerated 30 days before expiry, replaced `files` certificates are picked up without a restart (a failed reload keeps the previous certificate). Built-in ACME is **not implemented** (`tls.mode: acme` is rejected by config validation, TD-013); use `tls.mode: files` with a certificate from certbot/Caddy or a TLS-terminating proxy.
- **Time:** relies on system NTP; clock jumps invalidate nothing but are logged.

## 6. Release artifacts

Every `v*` tag builds a release (`.github/workflows/release.yml`) with the `.deb`, a CycloneDX SBOM (`sbom.cdx.json`), `SHA256SUMS` and `install.sh`. The package is **unsigned**, and there is no apt repository metadata or cosign signature/attestation yet (ROADMAP Item 13): the checksum proves the download matches the release, not who built it. Locally, `make build`/`make deb` produce the same artifacts without publishing them.
