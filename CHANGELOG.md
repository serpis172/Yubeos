# Changelog

All notable changes are documented here. Format: [Keep a Changelog](https://keepachangelog.com/), versioning: [SemVer](https://semver.org/).

## [Unreleased]

### Added (Phase 4–8 modules)
- **File Explorer (P4):** `internal/files` with a per-root `os.Root` jail (no `..`/absolute/symlink escape), paged listing, atomic streamed uploads, mkdir/rename/delete, streamed ZIP archives; `/files/*` API and the `/files` page with breadcrumb, multi-upload (409 → replace confirmation) and download links that keep `Range`.
- **Disk Manager (P5):** `internal/storage` (sysfs inventory, SMART read, text parsers for `zpool list` and `zpool status`, datasets, alias/tag metadata, expiring pool plans, scrub, guarded destroy) with a deterministic mock backend for `--demo`; `/storage/*` API and the `/disks` page. Pool writes call `zpool` from `yubeosd` and therefore need privileges the packaged unit does not grant yet (see ROADMAP P5).
- **Sharing (P6):** `internal/shares` (validated model, deterministic `/etc/samba/yubeos.conf` and `/etc/exports.d/yubeos.exports` rendering, drift detection, SQLite store), privileged `shares.smb`/`shares.nfs`/`shares.status` methods (`testparm` before replacement, `exportfs -ra` after); `/shares*` API and the `/sharing` page with drift chips and apply. The `smb.conf` include line and the SMB user mapping are still missing.
- **Add-ons lifecycle (P7):** `internal/addons` (manifest validation, catalogue with installed state, action allow-list), `compose.lifecycle` helper restricted to `/var/lib/yubeos/addons`, `/addons/catalog`, `/addons/{id}/manifest`, `/addons/{id}/action`, `DELETE /addons/{id}` (+`deleteData`), and install/start/stop/remove in `/addons` with an explicit permission confirmation.
- **Repo-Papers (P8):** `internal/repopapers` (GitHub Search and arXiv parsers, repository snapshot store, documented deterministic ranking with cold-start "estimated" state, topics, saved/hidden/read state), a 6 h refresh loop that runs in the background, `/repopapers/*` API and the `/repo-papers` page.
- **API tokens (TD-021):** self-service tokens with scopes `read|files|admin`, 1–365 day expiry, step-up creation, list/revoke and bearer authentication (no CSRF cookie needed). The scope list is stored, but only `admin` changes anything today: it maps to the admin role (refused to a non-admin creator), while `read`/`files` are not enforced per route, so a `read` token has the same access as a `user` session. UI in Security.
- **Global login cool-down (TD-018):** `auth.globalFailureLimit` / `auth.globalFailureWindowMinutes` (100 / 10 min by default) add a delay to every login while the window is saturated.
- **Password denylist (TD-017):** the policy builds its blocklist from ~180 curated stems × 20 suffixes, keeping entries of at least 12 characters; some leet spellings are listed explicitly, there is no algorithmic leet expansion.
- **Dashboard layout (Phase 2d):** `Preferences.dashboardLayout` plus drag-and-drop card ordering that survives reloads and is validated server-side.
- **Packaging (P9):** `scripts/build-deb.sh` + `make deb` build a real `.deb` (conffile config, sysusers, both units, AppArmor profile, maintainer scripts); `packaging/apparmor/usr.libexec.yubeos.yubeos-priv`; `scripts/soak.sh` + `make soak`; release checklist in `docs/RELEASE.md`.

### Added (Virtual Machines)
- **Virtual machines:** `internal/vms` (validated domain model, `Priv` backend over typed helper methods, deterministic `Mock` for `--demo`), helper-side libvirt/QEMU handling confined to `/var/lib/yubeos/vms` and `/var/lib/yubeos/isos` (allow-listed `virsh`/`qemu-img` arguments, qcow2 primary and data disks, optional ISO, no PCI passthrough, VNC on loopback), `/vms*` API (admin writes; deletion needs a step-up and the typed name) and the `/vms` page in English and Italian: OS label, live CPU/RSS and per-disk allocation from `virsh domstats`, GPU model (`none`/`virtio`/`virgl`), up to three data disks, and a browser serial console (`POST /vms/{name}/console` issues a single-use ticket after the step-up, `/ws/vms/console/{id}` attaches to the `vm.console` PTY handed over with `SCM_RIGHTS`). The page runs deletions and console opens through the step-up dialog. New `docs/modules/vms.md`; the AppArmor profile allows the libvirt socket and the two managed directories.

### Fixed
- **Disk Manager:** `zpool create/scrub/destroy` now run in `yubeos-priv` (`storage.pool.*`) instead of `yubeosd`, so creating, scrubbing and destroying a pool works on a packaged install (the daemon has no `/dev/zfs` access). The helper rebuilds the command from a validated intent — closed pool/layout/compression sets, disks confined to `/dev`, no duplicate entries, no caller-supplied flags — and the plan keeps its specification server-side instead of sending an argv across the API.
- **Security:** changing the password now requires a fresh step-up (TD-019) when a second factor is enrolled, instead of accepting the current password as the only proof; the Security page runs the change through the step-up dialog.
- **Repo-Papers:** a failing arXiv request no longer panics (write to a nil map in the status recorder); the 3 s arXiv throttle now has its own state, queues concurrent callers and honours the request context.
- **File Explorer:** paging cursor (`after`) now follows the display order (case-insensitive name, total order with a raw-name tie-break) and also works for `size`/`date` sorting, so no entry is repeated or skipped and clients cannot loop forever. The page loads further pages with "Load more" (folders over 500 entries were silently truncated), clears the selection when the folder changes and translates the remaining ARIA labels.
- **Sharing:** NFS options are written per client (`host(opts)`), so a read-only share no longer leaves the first of several hosts read-write; share names `global`/`homes`/`printers` are refused; control characters and `# ; % \ "` are refused in share paths; spaces in NFS paths are written as `\040`; Time Machine uses `vfs objects = fruit streams_xattr` and `fruit:time machine = yes` (the old `time machine` parameter does not exist in Samba) in a single `vfs objects` line.
- **WebAuthn:** public keys are parsed with `ecdsa.ParseUncompressedPublicKey` (validates the point on the curve) instead of the deprecated `elliptic` API.
- **Add-ons:** the permission review covered only what the manifest declared, while the compose file that actually runs was never inspected, so an add-on could declare nothing and still use `privileged`, `network_mode: host`, `docker.sock` or system bind mounts. Install now refuses a compose file that asks for more than the manifest declares (`CheckCompose`), and always refuses host namespaces, `/`-style bind mounts, `include` and `extends`; `sysctls`, `device_cgroup_rules` and `group_add` need `permissions.privileged`, and a namespace or `volumes_from` that names `container:<name>` or a service outside the file is refused. The helper allowlist is exercised against every combination the renderer can emit, not only the rich fixture.
- **Storage:** a mounted NVMe/MMC partition (`nvme0n1p2`, `mmcblk0p1`) was not attributed to its disk, so a root filesystem on NVMe did not mark the disk as boot and could be given to `zpool create -f`. Mounts on partitions and on stacked devices (LVM, LUKS, md, via `holders`) are now attributed to the physical disk; an unmounted holder (LVM physical volume, LUKS or RAID member) also counts as in use. First tests for the `/sys` inventory.
- **Root helper:** `shares.smb` / `shares.nfs` now accept only the shapes the renderer produces (allowlisted Samba parameters and NFS options; no `root preexec`, `include`, `[global]`, `no_root_squash`, line continuations), and a rejected NFS exports file is rolled back instead of staying in `/etc/exports.d`.
- **Terminal:** the root helper now refuses a PTY for an account whose passwd entry says `nologin`/`false` (a crafted request or `terminal.shell` could hand such an account a shell); an unprivileged helper, which can only ever run as itself, is unaffected.
- **Sharing:** `hostsAllow` accepts an IPv6 address with or without the brackets `exportfs` uses on the command line, stores it bare and renders it bare, because `exports(5)` forbids brackets in `/etc/exports` (they are a character-class wildcard there).
- **Storage plans:** each `Plans.Put` assigns a fresh random id and creation time; the id used to be derived from the command, so two identical plans shared one id and the second silently replaced the first.
- **WebSockets:** `AllowedHosts` are accepted with and without a port (as the HTTP CSRF check already did) and IPv6 literals are escaped for the glob matcher (the demo `[::1]:*` pattern was a character class).
- **Web UI (hardening):** the ZIP button is disabled while an archive request is in flight, and a terminal tab rename commits or cancels per tab instead of through one shared flag.
- **Web UI:** add-on start/stop/install/remove and terminal create/close now go through the step-up dialog; two simultaneous step-up requests share one dialog instead of leaving the first call pending forever; a terminal session that opened once and is gone stops retrying after ~40 s instead of reconnecting forever; renaming a terminal tab with Enter saves reliably and Escape no longer saves; the Repo-Papers refresh button is labelled "Refresh" and an `ok:false` answer or a failed save is shown; ZIP downloads survive Safari/Firefox, and a failed overwrite-upload or archive is reported; "sign out everywhere" asks for confirmation and no longer redirects on failure; revoking a device shows errors; deleting a share asks for confirmation and applying shows a notice; the setup page, the crash screen and the navigation label are translated into English and Italian.

### Removed
- Unused code reported by staticcheck (`validActions`, `roleOf`, `needs2faDTO`/`toNeeds2FA`, `noFactors`, `audit.hooks`, `cpu.primed`, test-only fields).

### Changed
- **VM console tests and VM-lab smoke:** `internal/api/vm_console_test.go` covers the console ticket with the mock backend (issuance, WebSocket attach, single use, expiry through an injected clock, different owner, unknown/stopped machine, pending-ticket cap); `make vm-test` now runs a `-tags vmlab` smoke on a real libvirt/KVM host (create, start, console open/resize/kill, stop, delete, disks gone). The ticket also expires on its own timer and pending tickets are capped at 16, so an abandoned console no longer keeps a PTY open.
- `yubeos-priv.service` now ships `SystemCallFilter=@system-service @mount` (deny list for clock/debug/module/raw-io/reboot/swap/obsolete), a capability set matching the privileged methods, and `ReadWritePaths` for the helper's writable paths (TD-014).
- OpenAPI grew from 41 to 74 operations and from 42 to 61 schemas for the new modules (33 operations and 19 schemas added, after the unserved `/jobs*` and `/audit` paths and their schemas were dropped); the duplicated `/auth/tokens` and `Token*` definitions were folded into the existing contract.
- The web client gained typed wrappers for every new endpoint; `api.gen.ts` is regenerated from the spec.

### Fixed
- `api/openapi.yaml` now contains only operations `yubeosd` serves: `/jobs`, `/jobs/{id}`, `/jobs/{id}/cancel`, `/audit`, the `Job`/`JobList`/`AuditEntry`/`AuditPage` schemas and the `jobs`/`audit` tags were removed, and `web/src/lib/api.gen.ts` was regenerated, so the generated client no longer offers endpoints that answer `404` (2026-11-29).
- Documentation now matches the code: removed the `zpool list -j` parser, the Hugging Face/Semantic Scholar/OpenAlex clients, the per-user file access, the helper-run `zpool` calls, the Repo-Papers startup refresh and server-side `hidden` filtering, the Samba managed blocks/rollback and the "`files` scope" enforcement from the as-built notes, CHANGELOG and ROADMAP (2026-11-29).
- The HTTP API overview, security/authentication/architecture/data-model notes, the appearance and add-on specs, the deployment guide, the tutorials and the README no longer describe features that do not exist: job registry and `/ws/events`, `/audit`, `/appearance/*`, SMART test jobs, dataset/snapshot CRUD, the add-on proxy and config form, built-in ACME, catalogue signatures and digest pinning, helper-verified step-up tickets, fs workers and per-user file access, SBOM/cosign/apt signing, and the `export-config`/`rollback` CLI commands (2026-11-29).
- `yubeos-priv.service` and its AppArmor profile now allow `/etc/exports.d`, where `shares.nfs` writes the exports fragment; without it `ProtectSystem=strict` made that write fail with `EROFS`.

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
- The `catalogues[].verify` setting now defaults to **on** when omitted (Go default and schema agree; a drift test guards all scalar defaults). This is only the configuration default: **no signature check is implemented**, so the value is accepted and recorded but never enforced.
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
