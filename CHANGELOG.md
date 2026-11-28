# Changelog

All notable changes are documented here. Format: [Keep a Changelog](https://keepachangelog.com/), versioning: [SemVer](https://semver.org/).

## [Unreleased]

### Added (Phase 4–8 modules)
- **File Explorer (P4):** `internal/files` with a per-root `os.Root` jail (no `..`/absolute/symlink escape), paged listing, atomic streamed uploads, mkdir/rename/delete, streamed ZIP archives; `/files/*` API and the `/files` page with breadcrumb, multi-upload (409 → replace confirmation) and download links that keep `Range`.
- **Disk Manager (P5):** `internal/storage` (sysfs inventory, SMART read, `zpool list/status` parsers for 2.2 text and 2.3 JSON, datasets, alias/tag metadata, single-use pool plans, scrub, guarded destroy) with a deterministic mock backend for `--demo`; `/storage/*` API and the `/disks` page.
- **Sharing (P6):** `internal/shares` (validated model, deterministic `smb.conf`/`exports` rendering inside managed blocks, drift detection, SQLite store), privileged `shares.smb`/`shares.nfs`/`shares.status` methods (`testparm`, `exportfs`, rollback on failure); `/shares*` API and the `/sharing` page with drift chips and apply.
- **Add-ons lifecycle (P7):** `internal/addons` (manifest validation, catalogue with installed state, action allow-list), `compose.lifecycle` helper restricted to `/var/lib/yubeos/addons`, `/addons/catalog`, `/addons/{id}/manifest`, `/addons/{id}/action`, `DELETE /addons/{id}` (+`deleteData`), and install/start/stop/remove in `/addons` with an explicit permission confirmation.
- **Repo-Papers (P8):** `internal/repopapers` (GitHub/arXiv/HF parsers, snapshot store, documented deterministic ranking with cold-start "estimated" state, topics, saved/hidden/read state), a 6 h refresh loop that never blocks requests, `/repopapers/*` API and the `/repo-papers` page.
- **API tokens (TD-021):** self-service tokens with scopes `read|files|admin`, 1–365 day expiry, step-up creation, list/revoke, bearer authentication (no CSRF cookie needed) and a role derived from the scopes that can never exceed the session's. UI in Security.
- **Global login cool-down (TD-018):** `auth.globalFailureLimit` / `auth.globalFailureWindowMinutes` (100 / 10 min by default) add a delay to every login while the window is saturated.
- **Password denylist (TD-017):** the policy expands ~200 common stems across suffixes, numbers and leet variants before the Argon2id hash.
- **Dashboard layout (Phase 2d):** `Preferences.dashboardLayout` plus drag-and-drop card ordering that survives reloads and is validated server-side.
- **Packaging (P9):** `scripts/build-deb.sh` + `make deb` build a real `.deb` (conffile config, sysusers, both units, AppArmor profile, maintainer scripts); `packaging/apparmor/usr.libexec.yubeos.yubeos-priv`; `scripts/soak.sh` + `make soak`; release checklist in `docs/RELEASE.md`.

### Changed
- `yubeos-priv.service` now ships `SystemCallFilter=@system-service @mount` (deny list for clock/debug/module/raw-io/reboot/swap/obsolete), a capability set matching the privileged methods, and `ReadWritePaths` for the helper's writable paths (TD-014).
- OpenAPI grew the 40 operations and 22 schemas for the new modules; the duplicated `/auth/tokens` and `Token*` definitions were folded into the existing contract.
- The web client gained typed wrappers for every new endpoint; `api.gen.ts` is regenerated from the spec.

### Fixed

### Added (Phase 3 terminal)
- Terminal sessions: `internal/pty` (PTY pair, `setsid` + `TIOCSCTTY`, window size, process-group termination), helper methods `pty.spawn` / `pty.resize` / `pty.kill` with the master fd handed to `yubeosd` over `SCM_RIGHTS`, and `internal/terminal` (1 MiB replay ring, per-client backpressure, per-user/detached limits).
- API: `GET/POST /api/v1/terminal/sessions`, `DELETE /api/v1/terminal/sessions/{id}`, `GET /ws/terminal/{id}`; remote sessions require a recent step-up, non-admins need `terminal.allowUsers`, administrators can list (`?all=1`) and kill any session.
- Web: `/terminal` page with tabs (rename/close), xterm.js (lazy-loaded), resize, reconnect with replay reset, theme-following colours, en/it strings.
- Config: `terminal.*` is now enforced; only `terminal.recordSessions` still logs a warning (not implemented).
- Tests: real PTYs (echo, `stty size`, resize, kill), helper-over-socket spawn with fd passing, manager lifecycle/limits/replay, REST + WebSocket bridge, demo spawner.

### Added (Phase 2 backend slice + Add-ons list)
- Add-ons panel: `GET /api/v1/addons` lists Yubeos-managed compose apps (read-only `compose.list` in `yubeos-priv`, built on `docker inspect`) and returns a safe URL per ADR-0018 (isolated `<id>.<addons.baseDomain>` origin or a LAN-IP direct link; same-host links are refused). The UI opens it with `target="_blank" rel="noopener noreferrer"`.
- Sidebar entries for installed add-ons; `--demo` ships three mock add-ons.
- `server.tls.mode=acme` (Let's Encrypt) is accepted and wired: it needs `server.tls.acmeDomains` and cannot be combined with `behindProxy`.

### Changed
- Repository identity: `github.com/serpis172/Yubeos`, Apache-2.0 confirmed. `auth.require2faForAdmins` replaced by `auth.require2fa: none|admins|all`. ADR-0010 superseded by ADR-0016.

### Added (Phase 1a/1b)
- `yubeos-priv` root helper (typed RPC over a Unix socket, peer-credential check, root-only methods), `yubeosctl` (`user add/reset`, `doctor`, `audit verify`).
- Argon2id credential store with pepper, one-time setup/reset links, credential epochs; password policy.
- Login, logout, `/auth/me`, setup, password change, session list/revocation; `__Host-` session cookies with rotation, CSRF + Origin checks, account lockout, escalating IP bans, enrollment-only sessions, trusted-proxy aware client IP / origin classification, `access.allowCidrs`.
- SQLite layer with embedded migrations and pre-migration backups; hash-chained audit log; YAML configuration.
- Login and setup pages; systemd units, sysusers, fail2ban filter; end-to-end smoke test against the real binaries.

### Fixed
- `api/openapi.yaml` now describes every endpoint the web client calls; `api.gen.ts` is regenerated from it (the CI step "generated API client is up to date" was failing).
- Demo mode no longer panics on password change and device revocation (no session exists there).
- CI: Go version comes from `go.mod`; race detector and coverage run separately and coverage is limited to first-party code. `scripts/pin-actions.sh` refuses to write empty SHAs.
- Catalogue signature verification now defaults to **on** when `verify` is omitted (Go default and schema agree; a drift test guards all scalar defaults).
- The optional HTTP→HTTPS redirect can no longer take the HTTPS service down; it validates the Host header and uses a temporary redirect.
- `--demo` binds to loopback only and refuses public addresses without `--allow-demo-public`.
- Self-signed certificates renew at runtime; `files` certificates reload on `SIGHUP`/every 6 h; public IPs are no longer written into the certificate SANs.
- `tls.mode=acme` is rejected by validation until implemented; `allowedHosts`, `files.roots`, `terminal.shell`, `access.allowCidrs` are validated; unenforced settings log warnings at startup.
- CSP `connect-src` no longer allows arbitrary `wss:` hosts; added `object-src 'none'`, CORP, wider Permissions-Policy, HSTS in remote mode.
- OpenAPI: `/healthz` documented at the server root; all endpoints from API.md present; shared 403/422/429 responses; validator now checks `$ref`s, path parameters and add-on path-traversal fixtures.
- Frontend: `api()` handles 204/non-JSON/timeouts/cancellation; mobile navigation drawer; distinct "not signed in" vs "server unreachable" states with Retry; no theme flash; `system` theme; error boundary; self-hosted fonts.
- Add-on UI isolation decided (ADR-0018): never same origin/hostname as Yubeos.

### Added
- **Remote access & authentication design:** [AUTHENTICATION](docs/AUTHENTICATION.md) (native Argon2id credentials in the root helper, passkeys, TOTP, recovery codes, trusted devices with rotation/reuse detection, step-up, lockout/bans) and [REMOTE-ACCESS](docs/REMOTE-ACCESS.md) (overlay VPN / tunnel / direct, `exposure: remote` guard rails, ACME, origin classification); ADR-0016/0017; OpenAPI auth contract; config keys + validation + tests.
- Initial architecture, security model, API/data contracts, module specifications and roadmap.
- Phase 0 implementation: `yubeosd` (HTTPS, self-signed TLS, config, security middleware, default-deny auth spine, `/healthz`, `/api/v1/system/info`, `--demo`), embedded React shell with theme tokens and generated API client, Makefile, CI workflow, GitHub templates, Apache-2.0 license.
