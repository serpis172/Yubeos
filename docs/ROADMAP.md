# Roadmap and Build Order

The project is built in **phases**. A phase is *done* only when its Definition of Done (DoD) is met, CI is green and docs are updated. Phases are ordered to avoid rework: **foundations → security spine → read-only features → write features → ecosystem → release.**

## Build rules (apply to every phase)

1. **Contract first** — OpenAPI + schema + DATA-MODEL change merges *before* implementation.
2. **Mock first** — every provider gets its mock; UI is built against `--demo`, then real providers are added.
3. **Read before write** — a module's read-only view ships before any mutating action.
4. **Vertical slice per PR** — migration → repo layer → API → UI → tests → docs.
5. **Risky spikes are time-boxed** and recorded as ADRs (S-1 … S-4).
6. **No phase starts until the previous DoD is met**, except documented parallel tracks (UI components ‖ backend).
7. Every phase updates the [tutorial](tutorial/README.md): status badges, command reference and screenshots.
8. Every phase ends with a tagged pre-release (`v0.N.0`) installable in the VM test lab.

## Dependency graph

```
P0 Foundations ─▶ P1 Core spine (auth, priv, shell, themes) ─┬▶ P2 Dashboard
                                                             ├▶ P3 Terminal   (needs S-3)
                                                             ├▶ P4 File Explorer
                                                             └▶ P5 Storage (5a→5e) ─▶ P6 Sharing
P1 ─▶ P7 Add-ons (needs P5 datasets for appdata) ─▶ P8 Repo-Papers (independent; can run ‖ P7)
P2..P8 ─▶ P9 Hardening & Release 1.0
```

## Phases

### P0 — Foundations · `v0.0.x` — **status: implemented (the two P0 deferrals were delivered in P1a)**
**Goal:** a repo where every later PR is cheap and safe.
**Deliver:** repo skeleton per [ARCHITECTURE §4.1](ARCHITECTURE.md#41-repository-layout-adr-0001); LICENSE, issue/PR templates, CODEOWNERS, Dependabot; `Makefile` (`make dev|test|lint|build|demo|docs`); Go module, `web/` scaffold (Vite+TS strict); CI (lint, unit, build, `govulncheck`, `npm audit`, OpenAPI lint, schema validation, link check); `api/openapi.yaml` with `/healthz`, `/system/info`, error model; config loader + schema; slog; DB open + migration runner + `0001_init.sql`; ADRs 0001–0014 accepted.
**DoD:** `make demo` serves an empty shell at `https://localhost:8443`; CI green on a PR from a fork; docs site/README render.
**Risks:** over-scaffolding → keep to what P1 needs (YAGNI).

**Status checklist** (verified by running the commands)

| Item | State |
|---|---|
| Repo skeleton, LICENSE (Apache-2.0), `.gitignore`, `.editorconfig`, templates, CODEOWNERS, Dependabot | ✅ |
| Go module, `cmd/yubeosd`, config (defaults → JSON file → `YUBEOS_*` env → flags; strict + validated), slog, graceful shutdown | ✅ |
| HTTPS with auto-generated self-signed ECDSA P-256 cert (reuse, renewal < 30 d, `0600` key) | ✅ |
| API spine: request IDs, access log, panic recovery, security headers/CSP, Host guard (DNS rebinding), RFC 9457 problems, **default-deny `require()`** (no auth yet ⇒ 401 outside `--demo`) | ✅ |
| Endpoints `GET /healthz`, `GET /api/v1/system/info` (contract in `api/openapi.yaml`) | ✅ |
| `--demo` mode (fake admin, mock capabilities; providers/seed arrive in Phase 2) | ✅ |
| Web: Vite + React 19 + TS strict, TanStack Query, router, shell (sidebar from the sketches, top bar, placeholders), 3 theme presets via tokens, generated API client, no-raw-colors check, embedded with `go:embed` (95 KB gzip) | ✅ |
| Tests: Go `-race` (api, config, tls, problem, clock, main) · vitest (nav, shell) | ✅ |
| CI workflow (go, web, contracts, docs links) and `make` targets | ✅ (workflow not yet run on GitHub) |
| ADRs 0001–0015 | ✅ |
| **Review hardening (2026-11-13):** config `verify` default, acme rejected until built, runtime TLS renewal + `SIGHUP`, non-fatal HTTP redirect, loopback-only demo, strict CSP, HSTS (remote), gzip, ETag, body limits, request IDs in problems, cached host probing, OpenAPI completed and reference-checked, mobile drawer, error boundary, no-flash theme, self-hosted fonts, DCO/CodeQL/gitleaks in CI | ✅ |
| SQLite open + migration runner + `0001_init.sql` | ✅ delivered in P1a (TD-010 closed) |
| YAML config decoding | ✅ delivered in P1a (TD-009 closed) |

### P1 — Core spine, authentication and remote access · `v0.1.0` — **status: 1a–1d ✅, 1e ✅ except the jobs tray and `/ws/events` (not implemented), P2 ✅ (2a–2d) — implemented and tested in a sandbox with Go 1.26 (`go.mod`); the CI workflow has never run on GitHub, and the acceptance tests in [AUTHENTICATION §11](AUTHENTICATION.md#11-acceptance-criteria-phase-1b1c) and [REMOTE-ACCESS §9](REMOTE-ACCESS.md#9-test-plan-phase-1d) still need the VM lab**
The largest security-critical phase; sub-phases are **sequential** (each builds on the previous), UI work (1e) can start in parallel after 1b's contract is merged.
- **1a Privilege spine:** `yubeos-priv` + RPC framing + method registry + audit + SQLite layer in `yubeosd` (clears TD-010) + YAML config (clears TD-009); in-process fake helper for demo; hostile-input tests.
- **1b Credentials & sessions:** credential store in the helper (Argon2id, calibration), `auth.password.*`, `setup` links + `yubeosctl user add/reset`, login/logout/me, sessions (hashed IDs, rotation, idle/absolute, origin class), CSRF + Origin checks, RBAC middleware (default-deny, already scaffolded), API tokens, audit hash chain, lockout + dummy hashing.
- **1c Second factors & devices:** TOTP (RFC 6238 vectors, replay protection), recovery codes, **WebAuthn passkeys**, challenges, **trusted devices** (rotation + reuse detection, revocation list), step-up window (`sessions.reauth_until`, checked by the API; there is no helper-verified ticket), enrollment-required flow.
- **1d Remote access:** origin classification + trusted-proxy parsing, `exposure: remote` guard rails (already enforced at config level), built-in ACME, HSTS, IP bans + global cool-down, `access.allowCidrs`, fail2ban filter, `yubeosctl lockdown` and `doctor --remote`, readiness endpoint.
- **1e Shell, login UI & Appearance:** login page (passkey first, password + 2FA, trust-device checkbox), enrollment wizard (QR, recovery codes), Security settings (devices, sessions, passkeys, tokens, remote status), theme engine + editor, i18n en/it. **Not delivered:** jobs tray and `/ws/events` (there is no job registry); themes and preferences go through `me/preferences`, not `/appearance/*`.
**Done so far (verified by unit tests, HTTP-flow tests and `test/e2e/auth-smoke.sh` against the real binaries):**

| Sub-phase | Delivered |
|---|---|
| 1a | `yubeos-priv` (typed RPC registry, peer-credential check, root-only methods, per-class timeouts), SQLite layer with embedded migrations + pre-migration backup, hash-chained audit log, YAML/JSON config (TD-009 ✅, TD-010 ✅), systemd units / sysusers / fail2ban filter, `yubeosctl` (`user add/reset`, `doctor`, `audit verify`) |
| 1b | Argon2id credential store, setup/reset links, login/logout/me/setup/password/devices endpoints, sessions with CSRF + Origin protection, lockout and IP bans, origin classification and trusted proxies, enrollment-only sessions, minimal login and setup pages |
| 1c | TOTP (RFC 6238, replay-proof), recovery codes, WebAuthn passkeys, login challenges, trusted devices with rotation/reuse detection, step-up window, enrollment-only sessions |
| 1d | Origin classification + trusted proxies, `exposure: remote` guard rails, HSTS, IP bans, global cool-down, `lockdown`, `doctor --remote`, readiness endpoint. Built-in ACME is **not** implemented (TD-013) |
| 1e | Shell, login/setup/security/appearance pages, theme engine + editor, i18n en/it. No jobs tray, no `/ws/events` |

**First action on a networked machine:** run `make deps` (it runs `go mod tidy`, which resolves `golang.org/x/crypto`, `golang.org/x/text`, `gopkg.in/yaml.v3`, `modernc.org/sqlite` and writes `go.sum`) and commit `go.mod`/`go.sum`; CI fails until then.

**Spikes:** S-1 (Argon2id ✅; WebAuthn in the helper pending), S-5 (ACME in a NAT/CGNAT-less lab with Pebble).
**DoD:** all acceptance criteria of [AUTHENTICATION §11](AUTHENTICATION.md#11-acceptance-criteria-phase-1b1c) and [REMOTE-ACCESS §9](REMOTE-ACCESS.md#9-test-plan-phase-1d) pass; a real browser signs in with a passkey and with password + TOTP + trusted device in the VM lab; unprivileged daemon verified (`ps`, capabilities, cannot read `/var/lib/yubeos-priv`); axe scan clean; priv hostile-input suite green; independent security review of the auth flow (CODE-REVIEW §1) before tagging.
**Risks:** WebAuthn library surface in a root process → helper has no network and a seccomp filter, library pinned and fuzzed; passkey RP-ID/hostname coupling → documented, tested with hostname change; Argon2id too slow on weak NAS CPUs → calibration at install.

### P2 — Dashboard · `v0.2.0`
2a collectors + ring buffers + `/metrics/*` + `/ws/metrics` (CPU, RAM+ARC, net) · 2b GPU (NVIDIA) + RAPL via helper + disk IO · 2c UI widgets per sketch, heat grid, responsive · 2d (optional) draggable layout.
**Status:** 2a–2c implemented (see [dashboard implementation notes](modules/dashboard.md#implementation-notes-backend)); 2d delivered — the card order is stored in `me/preferences` (`dashboardLayout`, validated server-side) and cards are reordered by drag and drop; real-hardware validation and soak test open (TD-031, `scripts/soak.sh`).
**DoD:** acceptance in [dashboard §6](modules/dashboard.md#6-acceptance-criteria-phase-2); soak test passes.

### P3 — Terminal · `v0.3.0` — **status: implemented with the ADR-0014 fallback spawner**
**Spike S-3 first** (systemd-run vs fork+Credential) → ADR-0014 finalised → `pty.spawn` + FD passing → WS bridge + ring buffer → xterm UI with tabs.
**Delivered:** `internal/pty` (PTY pair, `setsid` + `TIOCSCTTY`, resize, process-group kill), helper methods `pty.spawn/resize/kill` with the master fd over `SCM_RIGHTS`, `internal/terminal` (1 MiB replay ring, per-client backpressure, per-user limits, detached TTL), REST + `/ws/terminal/{id}` with step-up for remote sessions, `/terminal` page with tabs/reconnect (xterm.js, lazy-loaded), tests against real PTYs, en/it strings. As-built notes: [terminal §6](modules/terminal.md#6-as-built-notes-phase-3).
**Open:** spike S-3 (no systemd in the build environment — sessions use the documented fork+Credential fallback; `systemd-run --pty`, PAM session modules and `loginctl` visibility pending, TD-033); manual browser acceptance (vim/htop/tmux, 10-tab flood, 10 s/40 min disconnect) and a real `sudo` check in the VM lab. The packaged sandbox is also not compatible with the fallback spawner yet: `yubeos-priv.service` sets `NoNewPrivileges=yes` and the AppArmor profile denies `/home/**`, so a shell started by the installed helper cannot use `sudo` or write in its home (see [terminal §6](modules/terminal.md#6-as-built-notes-phase-3)).
**DoD:** [terminal §5](modules/terminal.md#5-acceptance-criteria-phase-3).

### P4 — File Explorer · `v0.4.0` — **status: implemented with the `os.Root` jail (ADR-0015 fallback)**
**Spike S-2:** fsworker model (SCM_RIGHTS, `openat2`) on both distros → list/stat → download/ZIP → upload (atomic) → mkdir/rename/delete → UI table with tree rows, upload queue.
**Delivered:** `internal/files` (per-root `os.Root` jail, no symlink escape, paged listing, atomic upload via temp+rename, mkdir/rename/delete, streamed ZIP), `/files/*` handlers, `/files` page (breadcrumb, selection, multi-upload with overwrite confirmation, download links with `Range`, ZIP of the selection), en/it strings. Every operation runs with the daemon's own account, not the signed-in user's: the kernel enforces the permissions of `yubeos`, so the two-user isolation the spec asks for is not implemented. The packaged `yubeosd.service` also runs with `ProtectSystem=strict`/`ProtectHome=yes` and no `ReadWritePaths` for `files.roots`, so a `.deb` install needs the roots in `ReadWritePaths=`: the package now generates that drop-in from `files.roots` (`yubeosctl dropin`, `postinst`, `doctor` check; real-systemd behaviour still to be confirmed in the VM lab, TD-022). The separate `fsworker` process was not needed because `os.Root` provides the same TOCTOU guarantees for the operations exposed. As-built notes: [files §6](modules/files.md#6-as-built-notes-phase-4).
**Open:** two-user kernel permission test and p95 on 10 k entries in the VM lab (S-2 pass criteria). The application-level per-user filter (Item 7 stage 1) is implemented: roots carry Linux groups, the API refuses a hidden root before touching the disk and a `ro` root refuses writes.
**DoD:** [files §5](modules/files.md#5-acceptance-criteria-phase-4); two-user permission test.

### P5 — Storage · `v0.5.0` — **status: 5a, 5b (read), 5c and 5d (plan/create/scrub/destroy) implemented; 5e partial**
- **5a Disks (read-only):** inventory + by-id identity + SMART read + UI list/detail/hover. *Fixtures from ≥ 3 real machines.*
- **5b Metadata & health:** alias/tags, system tags, SMART tests (job), health verdicts, dashboard disk widgets linked.
- **5c Pools (read-only):** `zpool list/status` text parsers (the 2.3 JSON format was planned but is not implemented), datasets read-only, UI.
- **5d Pools (write):** plan → create → scrub → replace → export; destroy with step-up; VM tests with virtual disks.
- **5e Datasets & snapshots:** CRUD, quotas, snapshot policies, rollback.
**Delivered:** `internal/storage` (sysfs inventory, SMART read, `zpool list/status` text parsers, dataset listing, alias/tag metadata in SQLite, plan → confirm with a server-side plan store, scrub, destroy guarded by name confirmation + step-up) with a `Mock` backend used by `--demo`; `/storage/*` handlers; `/disks` page (inventory, aliases, pool health/scrub, datasets). The write paths go through `yubeos-priv` (`storage.pool.create|scrub|destroy`): the packaged `yubeosd` runs as `yubeos` with only `CAP_NET_BIND_SERVICE` and cannot open `/dev/zfs`, so the helper rebuilds the command from a validated intent ([storage §8](modules/storage.md#8-as-built-notes-phase-5)). As-built notes and the parser fixture list: [storage §8](modules/storage.md#8-as-built-notes-phase-5).
**Open:** 5d replace/export, 5e dataset CRUD/snapshots/rollback, virtual-disk VM tests (TD-007), multi-distro `zpool status` fixtures (S-4).
**DoD:** [storage §7](modules/storage.md#7-acceptance-criteria) 5a/5d criteria; pool creation is unreachable without a plan and every destructive action needs step-up (destroy: typed name + step-up, no plan).

### P6 — Sharing · `v0.6.0` — **status: implemented (renderer, apply, drift, UI, install-time include, SMB passwords); Windows-client acceptance open**
Samba renderer + `testparm` validation + reload, NFS exports, share UI, service control, drift detection, SMB user mapping.
**Delivered:** `internal/shares` (validated share model, deterministic `smb.conf`/`exports` rendering with a managed-file header, drift detection against the files on disk, SQLite store, service layer), privileged `shares.smb` / `shares.nfs` / `shares.status` methods running `testparm` and `exportfs`, `/shares*` handlers, `/sharing` page with drift chips and "apply". As-built notes: [storage §9](modules/storage.md#9-as-built-notes-phase-6-sharing). The two install-time pieces are now in place: the `postinst` adds `include = /etc/samba/yubeos.conf` (`yubeos-samba-include`) and each user sets an SMB password from the Sharing page (`samba.setpassword`/`samba.userstatus`). The unit and AppArmor profile allow `/etc/exports.d` and `/var/lib/samba`.
**Open:** Windows-client acceptance and reboot persistence in the VM lab.
**DoD:** Windows client mounts/reads/writes per ACL; drift scenario handled; reboot persistence.

### P7 — Add-ons · `v0.7.0` — **status: 7a, 7b and the catalogue/manifest UI implemented; 7c proxy and signing open**
7a manifest schema + validator + local catalogue · 7b compose lifecycle jobs via helper (install/start/stop/update/rollback/remove) · 7c reverse proxy + sidebar entries · 7d signed official catalogue + permission review UI.
**Delivered:** `internal/addons` (manifest loading/validation against `schemas/addon.schema.json`, catalogue with categories and installed state, lifecycle action allow-list), privileged `compose.lifecycle` restricted to `/var/lib/yubeos/addons` with per-action argument validation, `/addons/catalog`, `/addons/{id}/manifest`, `/addons/{id}/action`, `DELETE /addons/{id}` (+`deleteData`), `/addons` page with install/start/stop/remove and a permission confirmation. As-built notes: [addons §6c](modules/addons.md#6c-implemented-lifecycle-and-catalogue).
**Open:** permission review from the signed manifest, rollback/update jobs, reverse proxy (TD-006), signature enforcement end-to-end.
**DoD:** [addons §7](modules/addons.md#7-acceptance-criteria-phase-7).

### P8 — Repo-Papers · `v0.8.0` (may run in parallel with P7) — **status: implemented (snapshots, ranking, topics, UI); Sources page minimal**
Sources + scheduler + cache → repo snapshots & ranking → papers ranking → topics → UI → Sources page.
**Delivered:** `internal/repopapers` (GitHub/arXiv/HF parsers, snapshot store, deterministic ranking with cold-start handling, topic filters, saved/hidden/read state, offline cache), a 6 h refresh loop that never blocks a request, `/repopapers/*` handlers, `/repo-papers` page with windows, topic filter, tabs and per-item actions. As-built notes: [repo-papers §8](modules/repo-papers.md#8-as-built-notes-phase-8).
**Open:** admin Sources page, per-source rate-limit telemetry, real-network snapshot quality (TD-008).
**DoD:** [repo-papers §7](modules/repo-papers.md#7-acceptance-criteria-phase-8).

### P9 — Hardening & Release · `v1.0.0` — **status: packaging, hardening config, soak script and checklist in place; VM/repo items open**
Packaging (`.deb`, apt repo, installer, upgrade/rollback tested), AppArmor, full security review ([CODE-REVIEW](engineering/CODE-REVIEW.md) pass over privileged code), pen-test checklist, load/soak tests, docs site, screenshots, demo video, issue triage, tech-debt burn-down ([TECH-DEBT](engineering/TECH-DEBT.md)), 1.0 changelog.
**Delivered so far:** `scripts/build-deb.sh` + `make deb` (conffile config, sysusers, both units, AppArmor profile, maintainer scripts), `packaging/apparmor/usr.libexec.yubeos.yubeos-priv`, `SystemCallFilter`/capability set/`ReadWritePaths` in `yubeos-priv.service`, `scripts/soak.sh` + `make soak`, the checklist in [RELEASE](RELEASE.md). The units now match the features they host for the file roots (generated `ReadWritePaths` drop-in) and for `zpool` (writes through the helper); the terminal still runs inside the helper's sandbox, so `sudo`, `$HOME` and the network are unavailable there (P3 notes, Item 4).
**Delivered 2026-12-06:** `.github/workflows/release.yml` (tests, `make build`, `.deb`, CycloneDX SBOM generated from `go.mod`/`package-lock.json` by `scripts/sbom.py`, `SHA256SUMS`, `install.sh`, GitHub release on a `v*` tag), `scripts/install.sh` (checksum-verified install), the Settings → System page, the audit log viewer (`GET /audit` + `/audit`, Item 12) with its unit-log tab (`GET /system/logs`, `logs.journal`), and health alerts (Item 5: `internal/health`, migration `0013`, the dashboard inbox, the webhook channel and `GET|PUT /settings/notifications`).
**Open:** apt repository and signature/attestation (Item 13), VM-lab acceptance (S-2/S-3/S-4, TD-007/TD-022/TD-031/TD-038/TD-040), screenshots, demo video, independent security review, 1.0 changelog finalisation.
**DoD:** clean install + upgrade from every previous pre-release on Ubuntu 24.04 and Debian 13; all P1–P8 acceptance tests green in nightly VM CI; zero open critical/high security findings.

## After 1.0 (candidates, unscheduled)

AMD/Intel GPU, alerts & notification channels (incl. new-device webhooks), OIDC/SSO login, DNS-01 ACME providers, WebAuthn-only enforcement mode, mdadm/LVM/btrfs backends, ZFS replication, native encryption UI, subdomain add-on proxy, ACME wizard, arm64, appliance ISO (`live-build`), optional LLM summaries for Repo-Papers behind an add-on boundary, generative backgrounds.

Items **5** (alerts), **6** (datasets/snapshots), **7** (file isolation), **8** (backup/restore), **11** (users from the UI), **12** (audit viewer) and **13** (apt repo/upgrade) are specified in [Proposed backlog](#proposed-backlog-items-58-and-1113) above; items 4 and 9 stay unscheduled until a VM lab and a test CA exist.

**Delivered ahead of schedule:** the Virtual Machines section ([vms](modules/vms.md)) — list, create, start, shut down, force stop and delete libvirt/QEMU domains through the helper. VNC console access, snapshots, extra disks and cloud-init remain candidates.

## Proposed backlog (items 5–8 and 11–13)

Unscheduled work with a design, not a wish. Items 4 (terminal sandbox) and 9 (ACME) are deliberately **not** specified here: both need a running systemd or a test CA, so writing them without being able to try them is guesswork. Priorities follow the debt scoring in [TECH-DEBT](engineering/TECH-DEBT.md); "effort" is calendar time for one developer who knows the code.

### Item 5 — Health alerts and notification channels · `internal/health` (new) · effort M–L · depends on nothing · **delivered 2026-12-06**
**Why.** The health data is already there (`zpool status`, SMART, dataset usage, login failures) but only exists when someone opens the page. A NAS that does not say "a disk is failing" or "the pool is degraded" is a data-loss risk, and this is the cheapest item on the list for the value it returns.
**What.** An event source that turns the collected state into alerts, plus channels and an inbox.
**Design.** Poller every 5 minutes and after any apply; rules: SMART `FAILED` or a reallocated/pending sector threshold, pool `DEGRADED`/`FAULTED`/`errors > 0`, scrub or resilver errors, dataset ≥ 90 % full, brute-force login window tripped, new device or API token created, add-on container restarting. One row per (rule, subject) with a state machine `open → acknowledged → resolved`, so a flapping disk does not produce a message per poll; per-rule silence ("until tomorrow"), global rate limit, retry with exponential backoff for delivery. Channels: in-app inbox first, then a generic JSON webhook (covers ntfy/Gotify/Slack-compatible endpoints); SMTP later behind the same interface. Delivery happens in `yubeosd` (it owns the network); the helper is not involved.
**Where.** New `internal/health` (rules, evaluator, notifier), migration `00xx_alerts.sql` (`alerts`, `alert_rules`, `notification_channels`), `internal/api/alerts.go` (`GET /alerts`, `POST /alerts/{id}/ack`, `GET/PUT /settings/notifications`), config `alerts.*` (channel URLs are secrets: config file mode 0600, never logged, never echoed by `GET`), a dashboard card and a Settings section, en/it strings. Reuse `internal/audit` for the "who acknowledged" trail.
**Acceptance.** Pulling one disk from a mirror opens exactly one alert within a poll and resolves it after the resilver; a webhook outage retries without duplicating; a channel URL never appears in logs, audit or the API response; the inbox is bounded (retention, e.g. 1000 rows).
**Delivered 2026-12-06.** `internal/health` (six rules over the snapshot `storage.Service` already produces: pool health, pool capacity, pool data errors, dataset capacity, SMART, disk temperature; one row per `(rule, subject)` behind a partial unique index, `open → acknowledged → resolved`, silence 1–168 h, resolved history bounded to 500 rows), migration `0013_alerts.sql`, a five-minute poller in `yubeosd` (immediate first run, partial snapshots never resolve an alert), the webhook channel with a minimum severity, two retries and a JSON event, `GET /alerts`, `POST /alerts/check`, `POST /alerts/{id}/ack`, `POST /alerts/{id}/silence`, `GET|PUT /settings/notifications` (admin, step-up for the channel; the URL is never returned, audited or logged), the dashboard inbox card and the Settings → System channel card, en/it strings, OpenAPI schemas, tests at the rule, store, delivery and handler layers. As-built notes: [health](modules/health.md). **Not covered:** SMTP, and the rules that need event sources which do not exist yet (brute force, new device/token, add-on restarts, scrub errors).

### Item 6 — Datasets and snapshots (P5e) · effort L · depends on TD-007 (VM lab)
**Why.** Snapshots are the undo button and the ransomware protection of ZFS; today the UI can only list datasets. Without them "ZFS" is a storage backend, not a feature users can rely on.
**What.** Dataset create/destroy/rename, quota and compression changes, snapshot policies, rollback, single-file restore from a snapshot.
**Design.** Helper methods `storage.dataset.create|destroy|set|rename` and `storage.snapshot.create|destroy|rollback|prune`, built exactly like `storage.pool.*`: the daemon sends a validated intent, the helper rebuilds the argv from closed sets (name `pool/dataset` without `..`, quota as `size|none`, compression from the allow-list). Policies are rows (`dataset, hourly/daily/weekly, keep`) evaluated by a periodic job in `yubeosd` that computes which `yubeos-auto-<freq>-<timestamp>` snapshots to keep and calls `prune`; rollback and destroy require step-up plus the typed name, rollback also refuses while the dataset is busy. `zfs send/recv` stays out (it is replication, not snapshots).
**Where.** `internal/storage/datasets.go`, `internal/storage/snapshots.go`, `internal/privd/storage.go`, migrations for `snapshot_policies`, routes `/storage/datasets*` and `/storage/snapshots*`, `/disks` dataset panel plus a dedicated page, en/it strings, [storage §7](modules/storage.md#7-acceptance-criteria) criteria 5e.
**Acceptance.** Create a dataset with a quota, snapshot it, change a file, roll back and see the old content; a policy keeps exactly N snapshots per frequency across restarts; destroy needs the typed name and a step-up; an invalid snapshot name is refused before `zfs` runs.

### Item 7 — Per-user file isolation · effort S–M for stage 1, L for stage 2 · depends on nothing · **stage 1 delivered 2026-12-04**
**Decision (2026-12-04): option C — hybrid.** Ship the application-level filter now and make the per-user worker the target. Option A alone cannot pass [files §5](modules/files.md#5-acceptance-criteria-phase-4) criterion 1 (two accounts) because the daemon can read everything; option B alone is the right end state but leaves every existing install with no filter at all for the weeks it takes to build the worker.
**Why.** Today every `user` sees every root of `files.roots` and every operation runs as `yubeos`: Alice can read, upload to and delete Bob's directories. The `ReadWritePaths` drop-in makes this more visible, not worse — before it, writes failed.
**Stage 1 (application filter) — delivered 2026-12-04.** `files.roots` accepts objects `{path, label, groups, mode}` next to the historical string form; a string root keeps meaning "visible to every signed-in user" (no silent lockout) and `doctor` names every such root. `internal/files` filters the root list per principal from the caller's Linux groups (`os/user`, 30 s cache, fails closed), every service method takes the caller, a hidden root answers `404` before `os.OpenRoot` runs, and `mode: ro` refuses upload/mkdir/rename/delete server-side. `readOnly` is in the `/files/roots` response, the page hides the write actions for such a root and says so when the account sees none. The `files` token scope is now enforced per route, so a `read` token cannot write (TD-021). Configuration is validated (absolute paths, Linux group names, `rw|ro`, no duplicate root or group) and the schema/OpenAPI/config example are updated; SMB shares keep their own `validUsers`/`validGroups`, so the two views can still differ until stage 2. Acceptance: `internal/files/visibility_test.go` (two accounts, hidden root indistinguishable from missing one, read-only root, stable IDs) and `internal/api/files_isolation_test.go` (handler layer and token scopes).
**Stage 2 (kernel isolation) — not implemented.** `cmd/yubeos-fsworker` started by the helper with the user's real `Credential` (uid, gid, supplementary groups), one per active session, idle-killed after 5 minutes, `openat2(RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS)` relative to a root dirfd, bulk data over `SCM_RIGHTS` (ADR-0015). The kernel then decides, so the filter becomes an optimisation and SMB/NFS/File Explorer agree on the same files.
**The four sub-decisions.**
*Visibility* — kernel-decided once stage 2 lands; until then "root → Linux group", with `$HOME` as an optional extra root. *Admin* — the administrator role sees every configured root (the owner of the machine is never locked out by a group name), while destructive actions still need the existing step-up window, time-boxed and audited; a non-admin sees a root through its own Linux groups. *Config* — objects with `groups`; the migration keeps string roots visible to all and records the `doctor` warning. *API tokens* — a token acts as its creator and never above it; enforce the scopes per route (`read` = `GET` only, `files` = the `/files/*` routes, `admin` = the admin role), which also closes the TD-021 gap.
**Consequence for the drop-in.** Writes move from `yubeosd` to the worker, so after stage 2 `ReadWritePaths=` belongs to `yubeos-priv.service` and `yubeosd` goes back to read-only; until then the drop-in stays on `yubeosd.service` ([DEPLOYMENT](DEPLOYMENT.md#3-manual-install)). Do not move it before the worker exists.
**Where.** `internal/files` (visibility + worker client), `internal/privd/fsworker.go`, `cmd/yubeos-fsworker`, `internal/api/files_handlers.go`, config schema for `files.roots`, [ADR-0015](adr/0015-fsworker.md) addendum, `internal/privd/shares.go` containment check unchanged.
**Acceptance.** [files §5](modules/files.md#5-acceptance-criteria-phase-4) items 1 and 5 with two real Linux accounts (the open criterion), plus: a filter bypass must not leak a root the caller cannot see, and p95 listing on 10 k entries stays under 300 ms (S-2).

### Item 7b — Yubeos access management · delivered 2026-12-04
**Why.** The Linux groups of `files.roots` decide visibility for one machine owner, not for a household: handing a folder to a friend meant editing YAML, creating a Linux account and knowing the machine's group names. **What.** Yubeos groups (sets of Yubeos accounts) and rules that grant `view`, `read` or `write` on a root or on any folder inside it, inherited by everything below; the highest matching rule wins, a root that has rules is decided only by them, and a root without rules keeps the old behaviour so no installation is affected. Enforced in `internal/files` on every request (listings filtered, unshared paths `404`, writes `403`), admin-only API with step-up and audit, and a Settings → Access page to manage groups, members and permissions. The administrator role sees every root. A second list denies whole **panels** per account or group (terminal, virtual machines, repo-papers, storage, sharing, add-ons, dashboard, files, security, access), enforced in the API and reflected by the sidebar; tags (`noVm`, `noTerminal`, …) are shorthands for a denial. **Not covered:** a `noPool1` tag hides that pool from the account, SMB/NFS shares keep `validUsers`/`validGroups`, and accounts now live in Yubeos with their own argon2id password (`docs/AUTHENTICATION.md` §9.1) — what remains is per-user SMB identity and kernel-level file isolation (`docs/modules/access.md` §6).

### Item 8 — Backup and restore of Yubeos state · effort M · depends on nothing · **CLI delivered 2026-12-06**
**Why.** A reinstall or a lost boot disk currently means recreating users, shares, disk aliases, add-on manifests and preferences by hand; the only safety net is the pre-migration copy.
**What.** A versioned, checksummed export of everything that is not user data, and a validating restore.
**Design.** `VACUUM INTO` for `yubeos.db` (already used by migrations), then a tar.gz with `manifest.json` (schema version, app version, timestamp, sha256 per member); export streams, import writes to a staging directory, verifies checksums, refuses a newer schema or an unknown member, takes a pre-restore backup, then migrates. Credentials are **not** exported: the verifier store lives in the helper and is deliberately out of reach — the manifest says so, and `--include-credentials` does not exist. Restore is admin + step-up + a typed phrase, and restarts the daemon at the end.
**Where.** New `internal/backup` (archive, verify, restore), `yubeosctl backup|restore`, `GET /system/export` (stream), `POST /system/restore` (upload), Settings section, en/it strings, [DEPLOYMENT](DEPLOYMENT.md#3-manual-install) runbook.
**Acceptance.** Export → wipe the state directory → import restores users, shares, aliases and preferences; a tampered archive is refused with the offending member named; a newer schema is refused; the pre-restore backup is always written before anything is replaced.
**Delivered 2026-12-06 (CLI half):** `internal/backup` (`Export` with `VACUUM INTO` + `manifest.json` format/`appVersion`/`schemaVersion`/sha256 per member, `Restore` with an allow-list, checksum and `integrity_check` validation, schema comparison and a mandatory pre-restore copy), `yubeosctl backup [--out]` and `yubeosctl restore <archive> [--restore-config] [--force]` (refuses while `systemctl is-active yubeosd`), tests for the round trip, a tampered member, an unknown member, a newer schema and the daemon guard. The archive carries the database and the configuration, never the credential store or file data. **Export over HTTP delivered 2026-12-06:** `GET /system/export` (admin) builds the same archive in a temporary file and serves it as a download, with the button in Settings → System, so a backup no longer needs a shell. **Open:** `POST /system/restore` with step-up and a typed confirmation (restore stays CLI-only because it replaces the database the daemon is using).

### Item 11 — Users management from the UI · effort M · depends on nothing (prerequisite for Item 7 stage 2) · **partly delivered 2026-12-05**
**Delivered (2026-12-05):** accounts, roles, enable/disable, password reset and the Linux mapping live in Settings → Access (Item 7b), and the page now creates the **Linux** account too: `createLinux` on `POST /users` and `PATCH /users/{username}` reaches `yubeos-userd` (own unit, socket and AppArmor profile), which runs `useradd` with a fixed argv. The console has `yubeosctl user add <account> --linux`. What remains of the original item: creating an account whose password comes from a setup link (today the page sets an argon2id password directly) and the `auth.user.*` helper methods it was designed around.
**Why.** Creating a user, resetting a password and disabling an account are the most frequent admin actions, and today they need a shell (`yubeosctl user add|reset`). Every Yubeos user is already a Linux account, which is exactly what Item 7 needs.
**What.** Admin-only CRUD over accounts: create, reset (setup link), disable/enable, role, list with last login and devices.
**Design.** New helper methods `auth.user.create|reset|disable|enable|list` reusing the account code `yubeosctl` already drives (`useradd --no-create-home`-style flags, groups `yubeos-admin`/`yubeos-user`, POSIX name allow-list, no shell), password set through the existing single-use setup link so no password ever crosses the API, sessions revoked on disable, every action audited with the actor. Admin + step-up; a non-admin gets `403`.
**Where.** `internal/privd/users.go`, `internal/auth` users service, `internal/api/users.go`, `/users` page (admin navigation), en/it strings, [AUTHENTICATION](AUTHENTICATION.md) section for the lifecycle.
**Acceptance.** A created user completes the setup link and signs in; disable revokes live sessions and refuses the next login; a `user` gets `403` on every route; no password appears in the audit log, the API response or the daemon log.

### Item 12 — Audit and log viewer · effort S–M · depends on nothing · **delivered 2026-12-06**
**Why.** The audit log is hash-chained and tamper-evident, but readable only through `yubeosctl audit verify`, and unit logs only through `journalctl`. During an incident nobody wants a shell, and an audit trail nobody reads is not a control.
**What.** A read-only page over the audit log and the recent unit logs, with filters and an export.
**Design.** `GET /audit?actor=&action=&from=&to=&cursor=` (admin, cursor pagination on the existing table), `GET /system/logs?unit=yubeosd|yubeos-priv&lines=` through a new allow-listed helper method (`journalctl -u <unit> -n <lines> --no-pager`, units from a closed set, lines capped), a visible warning when `audit verify` fails on the returned range, CSV export of a filtered page. No writes, no delete, no "clear log".
**Where.** `internal/audit` (query API), `internal/api/audit.go`, `internal/privd/logs.go`, `/audit` page and an admin-only navigation entry, en/it strings.
**Delivered 2026-12-06 (audit half):** `audit.Log.List`/`VerifyRange` with actor/action/time filters and id cursor paging (limit ≤ 200), `GET /api/v1/audit` (admin) returning the page plus the chain result for those rows, NDJSON/CSV export of the same page that is itself audited as `audit.export`, and the `/audit` page (filters, chain warning, exports) in the admin-only sidebar; OpenAPI schema `AuditEntry`/`AuditPage` and tests at the store and handler layers.
**Delivered 2026-12-06 (log half):** `logs.journal` in the helper (fixed `journalctl -u <unit> -n <lines> --no-pager -o short-iso` argv, unit from a closed list of three Yubeos units, 1–2000 lines), `journal.Normalize`/`Priv`/`Demo`, `GET /api/v1/system/logs` (admin) and the unit-log card on `/audit`; the handler is tested with an injected runner, so it never needs systemd. The packaged helper's AppArmor profile already allows reading the journal through `journalctl` as root; real-host behaviour belongs to the VM-lab checklist.
**Acceptance.** The viewer shows the same entries `audit verify` validates; a tampered row produces a visible warning instead of a silent list; the log fetch is bounded, unit-allow-listed and read-only; a non-admin gets `403`.

### Item 13 — Update path: apt repository, upgrade/rollback, self-check · effort M–L · depends on the VM lab (TD-007)
**Why.** Without a repository every installation is a `.deb` copied by hand with no security updates; P9 lists it as open and it is the difference between "installable" and "maintainable".
**What.** A signed apt repository published per release, a tested upgrade and rollback, and a `doctor` that checks the pieces the package assumes.
**Design.** `reprepro`/`aptly` layout with a published key and fingerprint in [DEPLOYMENT](DEPLOYMENT.md); a release workflow that builds the `.deb` and publishes it per tag; `postinst` runs `yubeosctl dropin --reload` and `yubeos-samba-include add` (already), `prerm` stops the units; rollback = `apt install yubeos=<previous>` with the DB backup `preinst` writes (migrations are forward-only, so the pair package+backup is the unit of rollback); `yubeosctl doctor` extends to DB schema version vs binary, drop-in freshness, Samba include, helper reachability, roots writability and `zpool` reachability through the helper, plus `systemd-analyze verify` on both units.
**Where.** `packaging/apt/`, `.github/workflows/release.yml`, `scripts/build-deb.sh`, `cmd/yubeosctl/doctor.go`, [DEPLOYMENT](DEPLOYMENT.md), [RELEASE](RELEASE.md).
**Acceptance.** Clean install and upgrade from the previous release on Ubuntu 24.04 and Debian 13 in the VM lab; rollback restores the working version and the matching database; `doctor` is clean on a fresh install and names every broken assumption otherwise.

## Version policy

SemVer. `0.x` may break config/DB with migration notes; from `1.0` DB migrations are automatic and config is backward-compatible within a major. Release train: pre-release at each phase DoD; patch releases as needed; minor every ~8 weeks after 1.0.

## Spike register

| ID | Phase | Question | Pass criteria | Recorded in |
|---|---|---|---|---|
| S-1 | P1 | Can the helper verify WebAuthn assertions (go-webauthn) and Argon2id fast enough, safely and reproducibly packaged? | Passkey register+login works on Chrome, Firefox, Safari and a hardware key; Argon2id login ≤ 300 ms on a 2-core NAS CPU; fuzz run clean | ADR-0016 addendum |
| S-5 | P1 | Does built-in ACME (autocert) obtain and renew certificates reliably in the VM lab? | Pebble CA: issue, renew at 30 d, survive restart, :80 redirect intact | ADR-0017 addendum |
| S-2 | P4 | Is the per-session `fsworker` (FD passing, `openat2`) fast and safe enough? | p95 list < 300 ms on 10 k entries; escape/TOCTOU tests pass | ADR-0015 (new) |
| S-3 | P3 | `systemd-run --pty` transient units vs `fork + Credential` for terminals | See [terminal §3](modules/terminal.md#3-process-model-adr-0014) | ADR-0014 |
| S-4 | P5c | Can `zpool status` text be parsed robustly across OpenZFS 2.2/2.3 outputs? | Golden tests from ≥ 10 captured outputs (healthy, degraded, resilvering, scrubbing, errors, spares, cache/log, removed disk) | ADR-0006 addendum |
