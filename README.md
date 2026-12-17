# Yubeos

> A web-managed homelab / NAS / home-server platform for Linux — a TrueNAS-style control plane that runs on top of a stock Ubuntu Server or Debian install.

<!-- status:begin (generated from docs/status.yaml by `make status`; do not edit by hand) -->

**Overall 90 %** · planned features 87 % · 1.0 gate 64 % · updated 2026-12-17

Weakest areas (the full scorecard is in [ROADMAP A.2](docs/ROADMAP.md#a2-scorecard)):

- Release & packaging — 58 %
- Virtual Machines — 60 %
- Add-ons — 68 %
<!-- status:end -->

**Status:** `beta` — Phases 1–8 are implemented: accounts/2FA/passkeys and API tokens, the live dashboard (with a draggable, persisted card order), the terminal (real PTYs, replay, tabs), the File Explorer, the ZFS Disk Manager, SMB/NFS sharing with drift detection, the add-on catalogue and lifecycle, and Repo-Papers. Phase 9 (packaging, hardening, release) is in progress: `make deb` builds the Debian package and [RELEASE](docs/RELEASE.md) lists what still has to be checked in the VM lab. See [ROADMAP](docs/ROADMAP.md).

---

## What is Yubeos?

Yubeos turns a plain Linux machine into a managed home server. A single static binary serves a web GUI from which you monitor hardware, manage disks and ZFS pools, browse and transfer files, open a real terminal, install containerised add-ons, follow trending open-source repositories and research papers, and restyle the interface — without leaving the browser.

It is a **platform layer**, not a new kernel or distribution. Linux, ZFS, Samba and Docker stay the source of truth; Yubeos orchestrates them through a small, audited privilege boundary.

| Section | What it does | Spec |
|---|---|---|
| **Dashboard** | Live CPU (per socket / per core), RAM (+ ZFS ARC), network, GPU, disk widgets | [dashboard](docs/modules/dashboard.md) |
| **File Explorer** | Tree/table browser, upload, download, basic file operations | [files](docs/modules/files.md) |
| **Disk Manager** | Disk inventory, SMART health, aliases/tags, ZFS pools, RAID layouts, SMB/NFS sharing | [storage](docs/modules/storage.md) |
| **Health alerts** | Pool, dataset and disk problems evaluated every five minutes, an inbox with acknowledge/silence, a webhook channel and the unit-log view | [health](docs/modules/health.md) |
| **Terminal** | Multi-tab PTY shell in the browser, per authenticated Linux user | [terminal](docs/modules/terminal.md) |
| **Virtual Machines** | QEMU/KVM domains through libvirt: create with the CPU/RAM/GPU/disks you choose, live utilisation, serial console in the browser, start, shut down, force stop, delete | [vms](docs/modules/vms.md) |
| **Add-ons** | Compose-based app catalogue and lifecycle, the CasaOS app store (183 apps, converted on install), container logs and direct links | [addons](docs/modules/addons.md) |
| **Repo-Papers** | Ranked GitHub repositories and papers by time window and topic | [repo-papers](docs/modules/repo-papers.md) |
| **Security & remote access** | Passkeys / password + TOTP, trusted devices, sessions, API tokens, remote-access readiness | [authentication](docs/AUTHENTICATION.md), [remote access](docs/REMOTE-ACCESS.md) |
| **Appearance** | Theme engine: colours, fonts, density, layout, presets, import/export | [appearance](docs/modules/appearance.md) |

## Design goals

1. **Professional and boring where it matters.** Predictable, typed, tested, documented.
2. **Least privilege.** The network-facing process is unprivileged; root actions and credentials live behind a minimal allow-listed helper.
3. **Safe to reach from outside.** Passkeys or password + 2FA, remembered devices, lockout/bans, trusted TLS, and an `exposure: remote` mode that refuses unsafe configurations.
4. **Linux stays the source of truth.** Yubeos never hides state that `zpool`, `smb.conf` or `docker` would show you.
5. **Contract first.** OpenAPI + JSON Schemas are written before the code that implements them.
6. **Develop anywhere.** A `--demo` mode with deterministic mock hardware lets you build the UI on a laptop (including Windows + WSL2).
7. **Small footprint.** One Go binary (UI embedded), SQLite, no external services.

## Documentation map

- **New here:** [Tutorial](docs/tutorial/README.md) — eight chapters from `make demo` to a real install, then the sections tour and the command reference.
- **Start here:** [Architecture](docs/ARCHITECTURE.md) → [Security](docs/SECURITY.md) → [Authentication](docs/AUTHENTICATION.md) → [Remote access](docs/REMOTE-ACCESS.md) → [Roadmap](docs/ROADMAP.md)
- **Contracts:** [API](docs/API.md) · [Data model](docs/DATA-MODEL.md) · [`schemas/`](schemas/)
- **Front end:** [UI design](docs/UI-DESIGN.md) · [Appearance module](docs/modules/appearance.md)
- **Working on it:** [Development](docs/DEVELOPMENT.md) · [Testing](docs/TESTING.md) · [Deployment](docs/DEPLOYMENT.md) · [Contributing](CONTRIBUTING.md)
- **Engineering policy:** [Code review](docs/engineering/CODE-REVIEW.md) · [Tech debt](docs/engineering/TECH-DEBT.md)
- **Decisions:** [ADR index](docs/adr/README.md) · [Open questions](docs/OPEN-QUESTIONS.md)

## Target platform (v1.0)

| | |
|---|---|
| OS | Ubuntu Server 24.04 LTS (primary), Debian 13 (secondary) |
| Arch | x86_64 (arm64 post-1.0) |
| Storage | OpenZFS (primary), single-disk ext4/XFS volumes |
| Containers | Docker Engine + Compose v2 |
| Browsers | Current Chrome / Edge / Firefox / Safari |

## Quick start (release asset)

```bash
curl -fsSL https://github.com/serpis172/Yubeos/releases/latest/download/install.sh | sudo bash
sudo yubeosctl user add <linux-user> --admin    # prints a one-time setup link: choose a password, enrol a passkey/TOTP
```

## Try it now (demo mode)

```bash
git clone https://github.com/serpis172/Yubeos && cd Yubeos
make deps && make demo     # https://127.0.0.1:8443 — loopback only, self-signed certificate, mock hardware, NO authentication
make dev                   # hot reload: backend (plain HTTP) + Vite on http://localhost:5173
make test lint             # Go (race) + web tests, vet, tsc, eslint, schema checks
```

Needs Go ≥ 1.26 and Node ≥ 22 (the CI uses Node 22; `npm ci` installs the locked versions). `--demo` refuses non-loopback addresses unless you pass `--allow-demo-public` (it has no login). Available: the shell, login with password plus a second factor (authenticator app, passkeys, recovery codes, trusted devices, step-up), the dashboard (live host metrics over WebSocket, history up to 30 days), the terminal (multiple tabs on real PTYs that survive a page reload, names restored per browser), the File Explorer, the Disk Manager, SMB/NFS sharing, the Add-ons catalogue and lifecycle (opened as direct links in a new tab), Repo-Papers, appearance preferences, alert rules with per-rule thresholds and silence, and the security page with the remote-access checklist and lockdown. TLS can use built-in ACME (`tls.mode: acme`, HTTP-01/TLS-ALPN-01; `server.tls.acmeDirectory` for a staging/private CA), files from certbot/Caddy, or a reverse proxy; `auth.mode: pam` is rejected (`native` only) and `auth.breachCheck` uses HIBP k-anonymity. A signed apt repository can be built with `packaging/apt/publish.sh`. The remaining gaps are listed in the [ROADMAP](docs/ROADMAP.md#a3-missing-nothing-exists): SMART self-test jobs, pool replace and import, VM snapshots and the add-on reverse proxy.

## License

Apache-2.0 — see [LICENSE](LICENSE).
