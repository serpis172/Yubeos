# Roadmap and Build Order

The project is built in **phases**. A phase is *done* only when its Definition of Done (DoD) is met, CI is green and docs are updated. Phases are ordered to avoid rework: **foundations → security spine → read-only features → write features → ecosystem → release.**

> **State after the eleventh pass of 2026-12-16: 85 % overall, 81 % of the planned features, 64 % of the 1.0 release gate.** Both halves build and test green: the Go side passes build, vet, `gofmt` and the full test packages, and the web job runs its own sequence end to end (`npm ci`, typecheck, lint, 120 tests in about 10 s, build, bundle budget, generated-client diff). Since the 2026-12-12 audit below (75 %) the passes closed the component library and form/badge migration (A-13), loading skeletons, toast and retry (A-16), the keyboard pass and focus trap (A-17), coverage gates (A-02), events (A-20), contracts (A-21), the paged app store (A-E04), one API client derived from the generated contract (A-E07), labelled row actions (A-E10) and, on 2026-12-16, lazy language dictionaries (A-E08) and history prefill limited to the visible dashboard cards (A-E09). What keeps the number down is everything that needs a real systemd/ZFS/Samba/Docker host (A-01, A-04, A-06…A-08), the remaining product gaps and the hand-rolled i18n exception (A-15). The findings and plan are in [Audit 2026-12-12](#audit-2026-12-12-state-scorecard-and-improvement-plan) and the current audit in [A.17](#a17-tenth-pass-2026-12-16--audit-and-improvement-plan) below; [A.9](#a9-second-pass-2026-12-12-evening)–[A.16](#a16-ninth-pass-2026-12-16) record the passes between them.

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

## Audit 2026-12-12: state, scorecard and improvement plan

Scope: code, architecture, UI and UX, measured on `main` at `887a766`. This section replaces the audit of 2026-12-11. It describes that tree: the fixes made later the same day are listed apart in [A.9](#a9-second-pass-2026-12-12-evening), and the items they close are struck through in place. The item IDs are unchanged (`A-M…` missing, `A-I…` incomplete, `A-E…` inefficient, `A-01…` plan), so a reference from another document still resolves. The new findings are `A-M16`, `A-I14` and `A-E13`, and the plan adds wave 0 for them.

### A.1 What was run (evidence)

Toolchain: Go 1.26.0 (the version `go.mod` declares), Node 24, npm 12, no root, no systemd.

| Command | Result |
|---|---|
| `go build ./...` | ✅ exit 0, no warnings |
| `go vet ./cmd/... ./internal/... ./web ./scripts/...` | ✅ exit 0 |
| `gofmt -l cmd internal web scripts` | ✅ empty |
| `go test -count=1 ./cmd/... ./internal/... ./web` | ✅ 35 packages ok, 519 `func Test…`, 112 test files, no FAIL |
| `go test -cover ./cmd/... ./internal/... ./web` | ✅ **59.0 % of statements** (target 70 %) |
| `npm ci --ignore-scripts` (the exact command of the `web` CI job) | ❌ **ERESOLVE**: `@vitejs/plugin-react@4.7.0` accepts vite 4, 5, 6 or 7 only; the lockfile has `vite 8.4.2` |
| `npm ci --legacy-peer-deps` | ✅ works, so it hides the break rather than fixing it |
| `npm run typecheck` (tsc strict) | ✅ exit 0 |
| `npm test` (vitest) | ✅ 26 files, 84 tests, 47 s wall time |
| `npm run build` | ✅ `index` 599.85 kB / **176.54 kB gz**, `xterm` 288.46 kB / 68.20 kB gz |
| `npm run lint` (eslint + no-raw-colors) | ❌ **20 errors in 12 files**, all from `eslint-plugin-react-hooks 7.1.1` |

**Two CI gates are red on `main` today.** The `web` job fails at `npm ci`, before lint runs, and it would fail again at `npm run lint` (17 × `react-hooks/set-state-in-effect`, 3 × `react-hooks/refs`). Both breaks arrived with the Dependabot merges of 2026-12-11: `vite` went to 8 without `@vitejs/plugin-react`, and `eslint-plugin-react-hooks` went to 7.1.1, which turns the new compiler rules into errors.

Not run here: Playwright (`web/e2e`, needs Chromium system libraries — TD-043), the VM-lab suites, `make deb`, `make soak`, `govulncheck`, CodeQL, `npm audit`, axe, contract tests.

Size: 54 315 lines of Go in 293 files (36 911 non-test), 18 190 lines of TS/TSX/CSS, 10 CSS modules (580 lines), 854 i18n keys in `en` and 855 in `it`, 117 documented paths in `api/openapi.yaml`, 148 handler and WebSocket registrations, `internal/api` 10 901 lines in 44 files, 16 database migrations.

### A.2 Scorecard

Percentages are the share of the intended 1.0 scope that is **implemented, tested and verifiable on this tree**. A feature that exists but was never run against the real system is capped at 80 %.

<!-- status:begin (generated from docs/status.yaml by `make status`; do not edit by hand) -->

| Area | Done | Basis (measured) |
|---|---:|---|
| Core platform: config, DB, migrations, API spine, middleware, jobs, backup | 88 % | 117 documented paths, 148 registrations, 16 migrations, `problem`/`origin`/`require` tests green; every JSON 2xx response of the API suite is validated against the OpenAPI document (77/104 documented operations, 27 allowlisted with a reason, A-I17); `Idempotency-Key` on retryable POSTs and `ETag`/`If-Match` on preferences, notification and SMTP settings (A-M18); `GET /ws/events` with all four topics published (`job`, `alert`, `addon`, `drift`), one shared socket per topic set per tab, every poll runs only while the socket is closed |
| Auth & security | 80 % | Argon2id, TOTP, passkeys, trusted devices, tokens, bans, step-up, audit chain, epoch fails closed for remote origins (TD-023); coverage 89.7 %, ACME absent, no helper-side step-up ticket |
| Storage (ZFS) | 72 % | Pools, datasets, snapshots, policies, single-file restore, export, scrub, destroy; SMART test jobs, replace and import absent, never run on real ZFS |
| Sharing (SMB/NFS) | 70 % | Renderer, apply, drift, SMB passwords; Windows-client acceptance and reboot persistence open |
| File Explorer | 84 % | Every operation, ZIP included, runs in the per-user worker (TD-039, TD-042 closed); labelled per-row Actions menu with keyboard support (A-E10); no drag-and-drop, no sortable columns, no virtualisation |
| Terminal | 78 % | PTY, tabs, replay, recordings, phone key bar; ADR-0014 fallback spawner, no persisted tab titles |
| Virtual Machines | 60 % | List/create/start/stop/delete/serial console; no snapshots, autostart, VNC proxy, extra disks, cloud-init |
| Add-ons | 68 % | Catalogue, store, lifecycle, logs, import; no reverse proxy, config form, port allocation, live logs, signed catalogue |
| Repo-Papers | 85 % | Snapshots, ranking, topics, sources switch; star growth needs own history (TD-008), no rate-limit telemetry |
| Dashboard | 91 % | Live WS + polling fallback, 30-day history, draggable cards; history prefill asks only for the visible card families and waits for the catalog (A-E09); card reorder and reset now work from the keyboard (A-I20); cards subscribe individually and the page no longer re-renders at 1 Hz, with updates paused while the tab is hidden (A-E14); cards use the shared `Card`, `Gauge`, `StatTile` and `CoreHeatGrid` primitives (A-I19); axe clean in both themes and viewports; NVIDIA only, no per-card range selector |
| Frontend platform | 84 % | TS strict, zero `any`, fresh generated types, one endpoint facade (`client.ts`) over the transport-only `api.ts` with request/response types derived from `api.gen.ts` (A-E07); lazy routes and lazy language dictionaries (A-E08: active language only, 13.7 kB gz en / 14.7 kB gz it, initial chunk 118.4 kB gz of 150), 21 chunks within budget; shared component library (`Card`, `Badge`, `EmptyState`, `Tabs`, `Dialog`, `ConfirmDialog`, `Drawer`, `Field`, `Breadcrumb`, `Tooltip`, `HoverCard`, `StatTile`, `Gauge`, `Sparkline`/`TimeChart`, `DataTable`, `TreeRow`, `CoreHeatGrid`, `JobProgress`, `Menu`) plus `Skeleton`, `Toast` and `LoadError`; every table but the CSV preview, every dialog, every status badge and every form field uses them; dashboard cards use the shared `Card`/`Gauge`/`StatTile`/`CoreHeatGrid` (A-I19); the app store is paged (24 cards) and fetches icons on intersection |
| UX, accessibility, i18n | 86 % | axe-core clean on 14 pages × 2 themes at 1280×720 and 390×844 (serious and critical), a Tab walk of six pages at both widths, a row action menu, a dialog focus trap and a command palette in the `web-e2e` job; five visual baselines per viewport (dashboard, files, alerts, appearance, login) and a horizontal-scroll check on every page at 390 px (A-M17); every control ≥ 32 px; skeletons, toast and retry on every data page; labelled row actions instead of icon-only buttons (A-E10); active language loads before the first render and switching fetches only the other dictionary, tested in Playwright (A-E08); dashboard cards can be reordered and reset from the keyboard (A-I20); alert severity, shell role/demo badge, custom-theme suffix and uptime units are translated; a failed language chunk now reports an error with retry; no `g d`/`?` shortcuts |
| Tests & QA | 84 % | 73.7 % Go coverage against a 70 % target, enforced by a ratchet in CI; every 1.0 target met (`auth` 89.7 %, `api` 67.7 %, `privd` 73.6 %), `metrics` 82.5 %, `priv` 88.9 %, `identity` 91.0 %, `backup` 78.4 %, `shares` 95.7 % (A-I03); response contracts validated against OpenAPI for 77/104 documented JSON 2xx operations with 27 allowlisted (A-I17); upgrade test from every schema version 0001–0016 (A-I18); 121 web tests in about 10 s; Playwright runs 45 cases (9 smoke, 4 axe, 20 keyboard, 12 visual) in the `web-e2e` job |
| Release & packaging | 52 % | `.deb`, units, AppArmor, SBOM, `install.sh`; no apt repository, no signatures/attestation, no upgrade/rollback run, no VM lab |
| Documentation | 93 % | Specs, ADRs, tutorial (linked from both READMEs); status tables are generated from this file; `make lab` writes a real-host report; full review pass on 2026-12-16 aligned API, architecture, security, deployment, modules and tutorials with the code, plus audit A.17 with the current gaps and acceptance criteria; the UI-DESIGN performance promises are still unmeasured |

**Overall 87 %.** Feature work alone: 83 %. 1.0 gate (tests + release + security acceptance): **64 %**, because it depends almost entirely on the VM lab (TD-007).
<!-- status:end -->

Read it as: *the product is broadly complete and both halves are green on this machine; the proof on real hardware is still missing.* Wave 0 is closed (2026-12-12); A.1/A.2 (VM lab, coverage gate) remain the path to 1.0.

### A.3 Missing (nothing exists)

| ID | Missing | Why it matters | Evidence |
|---|---|---|---|
| A-M01 | VM lab runner and nightly real-host suites | Blocks ~8 open items (TD-007, 022, 031, 038, 040, 041, 043, 044; S-2/S-3/S-4). Everything ZFS/Samba/Docker/systemd/AppArmor is fixture-only today | `docs/TESTING.md` §1, TD-007 |
| A-M02 | apt repository, package signing, upgrade/rollback path | No security updates for an installed box; P9 open item | ROADMAP Item 13, `packaging/apt/publish.sh` unrun |
| A-M03 | Built-in ACME | `tls.mode: acme` is refused; every remote install needs certbot/Caddy/Tailscale | TD-013, `cmd/yubeosd/main.go` |
| A-M04 | Add-on reverse proxy and single sign-on into add-ons | Add-ons open as direct links on their own host and port — no SSO, no isolation, no sidebar embed | TD-006, ADR-0018, no `ReverseProxy` outside the `BehindProxy` config flag |
| A-M05 | Add-on configuration form, port allocation, port-conflict detection, live logs | Install needs hand-edited compose values; logs are a bounded snapshot, not a stream | `docs/API.md` §3, `docs/tutorial/05-sections-tour.md` |
| A-M06 | SMART self-test jobs (`smartctl -t` short and long runs) and their result parsing | The disk page can show health but cannot start the test that proves it | no `smartctl -t` in `internal/storage`, `docs/API.md` §3 |
| A-M07 | Pool replace and import | A failed disk can only be replaced from the shell | ROADMAP P5 open, no `replace` in `internal/storage` or `internal/privd/storage.go` |
| A-M08 | VM snapshots, autostart, VNC proxy, extra disks, cloud-init | The section is usable but not a daily driver | `docs/modules/vms.md`, `docs/API.md` §3 |
| ~~A-M09~~ | ~~`/ws/events` event stream~~ **Closed 2026-12-14:** `internal/events` (hub with topics, a per-subscriber queue of 32 that drops the oldest frame instead of blocking) and `GET /ws/events` with `?topics=job,alert,addon,drift`; the job registry publishes every state change and the alert handlers publish a check, an ack and a silence. `JobsTray` and the Alerts page re-read on the frame and keep their poll as the fallback. Three Go tests plus four UI tests. **Extended 2026-12-16:** the add-on handlers publish `addon` (install, start, stop, restart, update, rollback, remove, compose import) and the share handlers publish `drift` (create, update, delete, apply, with the new drift list); every polling loop now re-reads on a frame with its poll only while the socket is closed. Five Go tests plus five UI tests | — | — |
| ~~A-M10~~ | ~~Contract tests (response validation against `openapi.yaml`)~~ **Closed 2026-12-13:** `internal/api/contract_test.go` validates every JSON body the suite produces against the response schema of the method and path, and `TestContractRejectsAnIncompleteBody` proves a missing required field fails | — | — |
| ~~A-M11~~ | ~~Accessibility and visual-regression automation~~ **Closed 2026-12-13:** `web/e2e/a11y.spec.ts` runs axe-core 4.14 on 14 pages in the dark and the light preset and fails on serious or critical findings; the `web-e2e` job runs it. Screenshot comparison is still absent | — | — |
| ~~A-M12~~ | ~~Mobile terminal key bar (Esc, Tab, Control, arrows)~~ **Closed 2026-12-12:** `TerminalPage.tsx` renders a key bar under the tabs below 900 px (Esc, Tab, ^C, ^D, ^Z, four arrows, 36 px targets) that writes to the live session through `TerminalView`'s `sendRef` | — | — |
| ~~A-M13~~ | ~~Alerts page and navigation entry~~ **Closed 2026-12-12:** `web/src/alerts/AlertsPage.tsx` (`/alerts`, sidebar entry under Dashboard) with the history, filters by state/severity/rule, resolution time, acknowledger, and the admin actions; `AlertsPanel` stays as the dashboard card | — | — |
| A-M14 | Screenshots, demo video, independent security review | Part of the 1.0 gate | `docs/RELEASE.md` |
| A-M15 | HIBP breach check (setting accepted, lookup absent) and `auth.mode: pam` | Both are accepted/stored settings that do nothing; `breachCheck` only logs a warning | `docs/AUTHENTICATION.md`, TD-037 |
| ~~A-M16~~ | ~~A `web` CI job that can install its own dependencies~~ **Closed 2026-12-12:** `@vitejs/plugin-react` `^5.2.0` (peer `vite ^8`) and `@eslint/js` `^9.39.5` (peer `eslint ^9`) replace the two versions that made `npm ci` exit 1; the lockfile is regenerated with plain `npm install` | — | — |

### A.4 Incomplete (exists, but not finished or not proven)

| ID | Incomplete | Measured gap | Target |
|---|---|---|---|
| ~~A-I01~~ | ~~Test depth on the security spine~~ **Closed 2026-12-15 (A-02):** `internal/auth` **89.7 %**, `internal/api` **66.9 %**, `internal/privd` **73.6 %**; every 1.0 coverage target met and enforced by the ratchet | — | — |
| A-I02 | Metrics collectors | **Partly closed (A-02):** fixture tests for every parser raised `internal/metrics` from **13.8 % to 58.0 %** (`/proc/stat`, `/proc/cpuinfo`, `/proc/meminfo` with and without ARC, `/proc/net/dev`, `/proc/diskstats`, `nvidia-smi`, RAPL wrap); still no fuzz target and no second captured version per parser | fuzz on the parsers and a second fixture per tool version |
| A-I03 | Other thin packages | `internal/journal` **100 %** since 2026-12-12 (`journal_test.go`: closed unit list, line bounds, demo tail, helper call and its error path); still thin: `internal/priv` 22.2 %, `internal/identity` 34 %, `internal/backup` 56.3 %, `internal/shares` 57 % | ≥ 70 % each, or an explicit exception in TESTING |
| ~~A-I04~~ | ~~Coverage is reported, never enforced~~ **Closed 2026-12-14 (A-02):** `scripts/check-coverage.sh` (`make coverage`, CI `go` job) is a ratchet against `coverage-baseline.txt`; floors failed under the total or a listed package and only move up. Today total **71.6 %** | — | — |
| ~~A-I05~~ | ~~Generated client freshness~~ **Closed:** the `web` job runs `npm run gen` + `git diff --exit-code src/lib/api.gen.ts` (it will work again once A-M16 is fixed) | — | — |
| ~~A-I06~~ | ~~Browser e2e~~ **Closed 2026-12-13:** the `web-e2e` CI job builds the UI and the daemon, starts the demo, installs Chromium with `--with-deps` and runs the 8 smoke cases plus the axe scan; all 10 pass locally | — | — |
| A-I07 | i18n | **Partly closed:** hand-rolled dictionary (`web/src/i18n/index.tsx`, documented exception) with `Intl.PluralRules` plurals, key parity + missing-key gate, and since A-E08 one chunk per language loaded on demand; **still open:** hardcoded strings bypass `check-i18n.mjs` (alert severity options, raw role, `" custom"` theme suffix, `d/h/m` uptime units); no ICU plurals; no page-by-page `LANG=it` audit | i18next (or documented exception), ICU plurals, CI key gate, strings removed from JSX |
| A-I08 | ~~File ZIP goes through the daemon~~ **Closed 2026-12-10:** `Archive` walks the worker (TD-042) | — | — |
| A-I09 | Terminal process model | ADR-0014 fallback: no PAM session, no `loginctl`, and the packaged helper's `NoNewPrivileges=yes` + AppArmor deny `/home/**` block `sudo` and writes in `$HOME` (TD-033) | run S-3 in the lab, then `systemd-run --pty` |
| A-I10 | Epoch/step-up hardening | the epoch check now fails closed for remote origins (TD-023 closed), but the helper still trusts the daemon's step-up window because no ticket is passed | end-to-end step-up ticket |
| A-I11 | Deferred 1.0 spikes | S-2 (fsworker p95 < 300 ms on 10 k entries), S-3, S-4 (`zpool status` fixtures from ≥ 10 outputs), S-5 (ACME) still have no result | record each in its ADR addendum |
| A-I12 | Packaging proof | `make deb` was run once; no install, upgrade, rollback, `systemd-analyze verify/security`, AppArmor denials or `postrm` test has run (TD-044) | one clean-install and one upgrade transcript per distro |
| A-I13 | Soak/load | `scripts/soak.sh` exists, never executed for an hour | TD-031: 24 h run, 3 dashboards + 2 terminals + upload loop |
| ~~A-I14~~ | ~~A green lint gate on `main`~~ **Closed 2026-12-12:** the 20 findings of `eslint-plugin-react-hooks` 7.1.1 are fixed in the code, with no `eslint-disable` and no rule downgraded. The 3 `react-hooks/refs` sites now write the ref in an effect; the 17 `react-hooks/set-state-in-effect` sites use derived state (default from query data, a draft keyed by subject or folder, or a remount via `key`) | — | — |
| ~~A-I15~~ | ~~Test-suite speed~~ **Closed 2026-12-12:** `pool: "vmThreads"` in `web/vite.config.ts`; the suite went from **31 s to 8.5 s** wall time (environment 50 % → 9 %) with the same 84 tests, and 86 today. `isolate: false` was tried and rejected: it leaks module state between files | — | — |

### A.5 Inefficient

| ID | Inefficiency | Where | Effect | Better shape |
|---|---|---|---|---|
| ~~A-E01~~ | ~~One JavaScript chunk for 12 pages~~ **Closed 2026-12-12:** every page except the dashboard is a lazy route and the QR encoder loads on demand; initial JS 176.87 → 143.65 kB gz, `npm run size` fails over 150 kB gz initial / 400 kB per lazy chunk | — | — | — |
| ~~A-E02~~ | ~~No component layer~~ **Closed 2026-12-14 (A-13):** `web/src/components` holds 22 component modules (`Card`, `Badge`, `EmptyState`, `Breadcrumb`, `Tabs`, `Tooltip`, `HoverCard`, `Dialog`, `ConfirmDialog`, `Drawer`, `Field`, `StatTile`, `Gauge`, `Sparkline`/`TimeChart`, `DataTable`, `TreeRow`, `CoreHeatGrid`, `JobProgress`, `Menu`, plus `Skeleton`, `LoadError`, `Toast`); every table, dialog, status badge and form uses them (A-E10 added `Menu` on 2026-12-16) | — | — | — |
| ~~A-E03~~ | ~~Polling replaces events~~ **Closed 2026-12-16:** every one of the ten loops re-reads on `/ws/events`; the poll interval runs only while the socket is closed (`useEventsConnected`), and components share one socket per topic set | ~~10 query loops: jobs 3–15 s, jobs on System 4 s, system 30 s, …~~ now fallback-only | ~~up to 8 background request loops per open tab~~ one socket per topic set | — |
| ~~A-E04~~ | ~~App store renders the whole catalogue~~ **Closed 2026-12-16:** 24 cards per page with Previous/Next and a page counter; a card icon is fetched only when the card approaches the viewport (`IntersectionObserver`, placeholder glyph until then) | `web/src/pages/AddonsPage.tsx`, test in `Addons.test.tsx` | — | — |
| A-E05 | God package | `internal/api` mixes routing, handlers, middleware, host facts and console tickets | reviewed 2026-12-13 (A-18): 57 files, largest 540 lines, `server.go` 224 lines and wiring only — acceptable without further splitting | re-open only when a file passes ~600 lines or `server.go` grows past wiring |
| ~~A-E06~~ | ~~Status duplicated in five documents~~ **Closed 2026-12-13:** the README summary and the ROADMAP scorecard are generated from `docs/status.yaml` by `make status`; `make status-check` (CI, `go` job) fails when a table is stale | they already disagree (A.7) and cost time at every release | — | — |
| ~~A-E07~~ | ~~Hand-written client next to the generated one~~ **Closed 2026-12-16:** `api.ts` is transport only (`ApiError`, `Problem`, `api`/`apiRaw`/`apiText`/`apiBlob`, `json`, `setCsrfToken`); `client.ts` holds every endpoint function with `ApiResult`/`ApiInput`/`Schema` derived from `api.gen.ts` (`paths` and `components["schemas"]`), re-exports `ApiError`/`setCsrfToken`, and every UI import uses it. Tightening the types exposed 12 wrong OpenAPI response contracts, all corrected in `api/openapi.yaml` and regenerated (`RepoPaperSources` added) | — | — | — |
| ~~A-E08~~ | ~~Both languages always bundled~~ **Closed 2026-12-16:** `i18n/index.tsx` uses one dynamic import per dictionary; `main.tsx` awaits `initI18n()` before the first render, `setLang()` fetches the other dictionary only when the user switches; initial chunk 146.4 → **118.4 kB gz**, `en` 13.7 and `it` 14.7 kB gz as separate chunks (only the active one is requested). Unit tests + Playwright case `loads only the active language and fetches the other one on switch` | — | — | — |
| ~~A-E09~~ | ~~Metric history prefill asks for every series~~ **Closed 2026-12-16:** `historySeriesFor(devices, showVirtual)` in `web/src/dashboard/live.ts` asks only for the families of the rendered cards (CPU, memory, visible network interfaces, GPU, disks, system) and waits for `/metrics/catalog`; `MetricsStore.seed` is idempotent, so a later prefill fills only new series. Unit tests cover the selector, the single request and the virtual-interface expansion | — | — | — |
| ~~A-E10~~ | ~~Per-row icon actions~~ **Closed 2026-12-16:** shared `Menu` (`web/src/components/Menu.tsx`): visible `Actions ▾` button, portal `role="menu"` with 34 px `menuitem`s, Arrow/Home/End/PageDown/PageUp/Escape/Tab keys, focus to first item and back to the trigger, closes on outside pointer, wheel, touch scroll, resize or focus leaving. `/files` rows use it (Open, Download, Extract ZIP, Share this folder, Rename, Delete) and `Page.module.css` loses `.iconButton`; unit tests in `components.test.tsx` and `FilesPage.test.tsx`, e2e case `a row action menu works with the keyboard` | — | — | — |
| ~~A-E11~~ | ~~No loading skeletons~~ **Closed 2026-12-13:** `web/src/components/Skeleton.tsx` (bars, `SkeletonTable`, reserved height, `prefers-reduced-motion`) replaces the bare loading text on Access, Files, Disks, Sharing, VMs, Add-ons, Repo-Papers, System, Audit, Alerts, Security, the library and the route fallback | — | — | — |
| ~~A-E12~~ | ~~Stale phase numbers in navigation~~ **Closed 2026-12-12:** `nav.ts` no longer carries phase numbers and `Placeholder` is translated | — | — | — |
| A-E13 | Test environment rebuilt per file | `web/vitest.config.ts` uses the default isolation | 20.4 s of 47 s spent creating jsdom | `pool: 'vmThreads'` or `isolate: false` with the shared `userEvent` setup |

### A.6 Improvement plan

The order follows cost of delay: wave 0 repairs the red gate (hours), wave 1 unblocks the 1.0 tag, wave 2 closes the product gaps a user hits, wave 3 fixes the UI platform, wave 4 pays down architecture and doc debt. Each item names what to do, where, and how to accept it.

#### Wave 0 — the gate is red (do now; ~1 day)

**A-22 · Make `npm ci` work again (A-M16)** · effort XS · **done 2026-12-12**
- Bump `@vitejs/plugin-react` from `^4.3.0` to `^5.2.0` (the first release whose peer range includes `vite ^8.0.0`) in `web/package.json`, then regenerate `web/package-lock.json` with plain `npm install` — no `--legacy-peer-deps` anywhere, because CI runs the plain command. Latest is `6.3.1`; take it only if the Vite 8 Babel/oxc peer set is wanted, otherwise `5.2.0` keeps the same plugin API.
- Remove the `--legacy-peer-deps` habit from the local instructions (`docs/DEVELOPMENT.md`) if it appears there.
- Acceptance: `npm ci --ignore-scripts` exits 0 from a clean `node_modules`, then `npm run typecheck`, `npm run lint`, `npm test`, `npm run build`, `npm run gen && git diff --exit-code` all pass in that order — the same sequence the `web` job runs.

**A-23 · Make `npm run lint` green (A-I14)** · effort S · **done 2026-12-12** · 20 errors in 12 files
- Decide the rule policy first and write it in `web/eslint.config.js`: keep `react-hooks/set-state-in-effect` and `react-hooks/refs` at `error` (they catch real render loops), and use a comment plus a scoped `eslint-disable` only where the effect is genuinely a subscription to an external store.
- Fix the 3 `refs` errors by assigning inside an effect (`useLatest` helper in `web/src/lib/`) instead of during render: `dashboard/live.ts:27`, `prefs/PrefsProvider.tsx:46`, `terminal/TerminalView.tsx:43`.
- Fix the 17 `set-state-in-effect` errors by removing the derived-state effect: compute with `useMemo` from props/query data, or key the component so it remounts (`FilesPage`, `SharingPage`, `DatasetPanel`, `Recordings`, `TerminalPage`), or move the reset into the event handler that causes it (`AccessPage`, `CommandPalette`, `Shell`, `SystemPage`, `RepoPapersPage`, `FileViewer`).
- Acceptance: `npm run lint` exit 0 with no new `eslint-disable` without a one-line reason, `npm test` still 84/84, and no page loses its state reset (check the five flows named above in `--demo`).

#### Wave 1 — 1.0 gate (next; ~4–6 weeks of one developer)

**A-01 · VM lab runner (A-M01)** · effort L · depends on nothing · unblocks 8 items
- Add a self-hosted runner (Ubuntu 24.04 + ZFS module + Samba + Docker + libvirt/KVM) and a nightly workflow that runs: `make e2e` (helper as root, two real Linux users), `make vm-test`, `scripts/soak.sh SOAK_SECONDS=3600`, the Playwright suite, and the `systemd-analyze verify/security` checks.
- Record one transcript per distro (Ubuntu 24.04, Debian 13) for install → upgrade → rollback.
- Acceptance: a nightly run that executes S-2, S-3, S-4, TD-022, TD-031, TD-038, TD-040, TD-041, TD-043 and TD-044 and stores the logs as artifacts; every `TD-` item that says “VM lab” gets its result in the register.

**A-02 · Coverage gate and security-path tests (A-I01…A-I04)** · effort M · **done 2026-12-15**
- Write table tests for `internal/auth` (session lifetime/rotation, idle vs absolute, CSRF/Origin matrix, lockout counters, token scopes, enrollment-only, step-up windows), `internal/api` (RBAC matrix per route family: 401/403/404/409), `internal/privd` (every method's validation failures).
- Add golden fixtures for `internal/metrics` parsers: `/proc/stat`, `/proc/cpuinfo`, `/proc/meminfo` (with and without ARC), `/proc/net/dev`, `/proc/diskstats`, `nvidia-smi --query-gpu` output, RAPL; plus a fuzz target per parser.
- Add a test for `internal/journal` and lift `internal/priv` (22.2 %), `internal/identity` (34 %) and `internal/shares` (57 %) above 70 %.
- **Shipped 2026-12-14:** `scripts/check-coverage.sh` and `coverage-baseline.txt` (a ratchet: the run fails under the floor of the total or of a listed package, and a floor only moves up) replace the `coverage summary` step that printed a number and continued; `internal/metrics` gained fixture tests for every parser (`/proc/stat`, `/proc/cpuinfo`, `/proc/meminfo` with and without ARC, `/proc/net/dev`, `/proc/diskstats`, `nvidia-smi`, RAPL wrap) and went from **13.8 to 58.0 %**. Measured total 66.4 %. **Still open:** the `internal/auth` (43.9 %), `internal/api` (57.0 %) and `internal/privd` (53.1 %) table tests, `internal/priv` (22.2 %) and `internal/identity` (34 %).
- **Shipped 2026-12-15:** the table tests the item asked for. `internal/auth` 43.9 → **89.7 %** (TOTP enrolment, login and recovery codes, challenge binding to address/browser/attempts/expiry, passkey registration, login, counter-regression flagging, removal and the last-factor rule, step-up windows, trusted-device rotation, grace and reuse detection, revoke/expiry/listing, session store helpers, health counters, purge, the Yubeos-password paths). `internal/privd` 53.1 → **73.6 %** (the whole `vm.*` family against a fake `virsh`/`qemu-img` on `PATH` and scratch directories: host, list, create with validation and cleanup, action, delete, serial console, CPU sampling, XML rendering). `internal/api` 57.0 → **66.9 %** (Disk Manager, Repo-Papers and File Explorer route families: RBAC, step-up, typed-name confirmation, single-use plans, 404/409/422/503, library isolation). Floors raised in `coverage-baseline.txt`; total **71.6 %**.
- Acceptance: total ≥ 70 % ✅ (71.6 %), `auth` ≥ 80 % ✅ (89.7 %), `privd` ≥ 70 % ✅ (73.6 %), `api` ≥ 65 % ✅ (66.9 %), CI fails under the threshold ✅ (ratchet).

**A-03 · Front-end checks that never ran (A-I06, A-M11)** · effort M · **shipped 2026-12-13 (not yet run on GitHub)**
- `web` job: `npx playwright install --with-deps chromium`, start the demo (`--demo --no-tls`), run `npm run test:e2e`; keep the generated-client diff step.
- Add `@axe-core/playwright`; scan each page in two themes; fail on serious/critical violations.
- **Shipped:** a separate `web-e2e` job in `.github/workflows/ci.yml` (build UI and daemon, wait for `/healthz`, `npx playwright install --with-deps chromium`, `npm run test:e2e`, daemon log on failure) and `web/e2e/a11y.spec.ts`. The scan injects the `axe-core` build from the dev dependency instead of adding `@axe-core/playwright`: one less wrapper and the same ruleset. **Run locally on 2026-12-13:** 8 smoke cases and 2 axe cases pass against `yubeosd --demo` (10/10 in 22 s). **Not observed:** the job on GitHub's runners.
- Acceptance: the `web` job green end to end, with the Playwright report attached.

**A-04 · Release path (A-M02, A-I12)** · effort M–L
- Publish the apt repository from a real host with a signing key; add the key fingerprint to [DEPLOYMENT](DEPLOYMENT.md).
- Test: clean install → upgrade from the previous tag → rollback with the `preinst` database copy → `postrm` removes the drop-in and the Samba include.
- Acceptance: one transcript per distro, `apt install yubeos=<previous>` restores a working binary and schema, `doctor` is clean on a fresh install.

**A-05 · Stale documentation (A.7)** · effort S · **done 2026-12-12**, except two rows
- Correct every statement listed in A.7 in one PR; add that list to the DOC-CHECK step of the release checklist.
- **Shipped:** README (gaps), `DATA-MODEL` (`snapshot_policies`), the tutorial tour (pools, datasets, sources, terminal keys, new Alerts section), `API` (`PATCH /repopapers/sources`), UI-DESIGN §1/§3 (shortcuts and the component inventory are marked as not built), `TESTING` §1 (axe/k6/Lighthouse marked planned, fsworker note), `modules/health.md` (the new page), and both READMEs now link the tutorial. **Also fixed:** the two broken screenshot links in `modules/files.md` and the tour (`images/…` → `../images/…`), the three `DEPLOYMENT.md#3-manual-install` anchors, and the table-cell counts (a script over API, ARCHITECTURE, TECH-DEBT, ROADMAP, TESTING, SECURITY, storage and files finds no row whose cell count differs from its header). **Still open:** only the UI-DESIGN §6 performance promises, which cannot be corrected before the checks run.
- Acceptance: no statement in A.7 remains, and a reviewer can follow README → ARCHITECTURE → module spec without meeting a contradiction. A link check does not catch a false sentence, so this stays a manual step.

#### Wave 2 — product gaps (v1.1; ~8–10 weeks)

**A-06 · Add-on platform (A-M04, A-M05)** · effort L · needs DNS-01 ACME
- Reverse proxy per add-on with an isolated origin (ADR-0018), SSO through the session cookie, sidebar entry that opens inside Yubeos.
- Generated configuration form from the manifest schema, port allocation from `addons.portRange` with conflict detection, health wait, SSE log stream.
- Acceptance: install an add-on with a required value, reach it under its own hostname with no second login, see logs live, remove it and lose the route.

**A-07 · Storage completion (A-M06, A-M07)** · effort L · needs the lab
- SMART test start/poll/results; pool replace and import; `zpool`/`zfs` JSON parsers where the version supports them (keep the text parser as fallback); expose the quotas/compression panel the spec describes.
- Acceptance: a SMART short test started from the UI finishes and its verdict appears; a pulled mirror disk is replaced from the UI and the pool resilvers; `zpool import` of an exported pool works with the plan/confirm flow.

**A-08 · Virtual Machines (A-M08)** · effort M–L
- Snapshots (create/revert/delete), autostart flag, VNC proxy bound to the session (no 127.0.0.1-only socket), extra disks, optional cloud-init.
- Acceptance: snapshot → change → revert; autostart survives a host reboot; the console opens from a remote browser without a local tunnel.

**A-09 · Alerts surface (A-M13)** · effort S–M · **done 2026-12-12**, except the per-rule settings
- `/alerts` page (filters: rule, severity, state, subject; history with resolution time), nav entry under core, per-rule enable/threshold/silence in Settings, retention bound. Reuse `AlertsPanel` for the dashboard card.
- **Shipped:** the page, the filters by state/severity/rule, the duration of a resolved alert and the acknowledger, the sidebar entry; the retention bound (500 resolved rows) was already in the store. **Not shipped:** per-rule thresholds and per-rule silence in Settings — today the thresholds are constants and silence is per alert.
- Acceptance: an alert raised in the demo is findable from the nav, acknowledged and later shown as resolved with its duration.

**A-10 · File Explorer polish (A-E10)** · effort M
- Drag-and-drop upload with a queue, sortable columns, virtualised listing above ~500 rows, keyboard multi-select, labelled row actions.
- Acceptance: drop 200 files → one queue with per-file status; sort by size/date; axe clean on the page.

**A-11 · Terminal (A-M12, A-I09)** · effort M · needs the lab · **key bar done 2026-12-12**
- `systemd-run --pty` spawner when available (S-3) with the fallback kept; mobile key bar; tab titles stored per user so a reload restores them.
- **Shipped:** the key bar (Esc, Tab, ^C, ^D, ^Z, arrows) under 900 px. **Open:** the spawner and the persisted tab titles.
- Acceptance: `sudo` and `$HOME` writes work from the packaged install; a phone can press Esc/Tab/Ctrl/arrows; reload restores tabs and names.

**A-12 · TLS and auth settings that do nothing (A-M03, A-M15)** · effort M
- ACME with HTTP-01 and TLS-ALPN-01 (S-5), renewal and cache; implement the HIBP k-anonymity lookup or reject `auth.breachCheck: true` in validation; same rule for `auth.mode: pam`.
- Acceptance: a Let's Encrypt staging certificate is issued and renewed; a breached password is refused with the setting on; no accepted setting is silently ignored.

#### Wave 3 — UI platform and UX consistency (~6–8 weeks)

**A-13 · Component library (A-E02)** · effort L · **done 2026-12-16**
- Create `web/src/components` with the inventory in [UI-DESIGN §3](UI-DESIGN.md): `Card`, `StatTile`, `Gauge`, `TimeChart`, `DataTable`, `Dialog`, `ConfirmDialog`, `Drawer`, `Toast`, `Badge`, `EmptyState`, `Skeleton`, `Tabs`, `Field`. Tokens only, typed props, tests per component.
- **Shipped:** 19 shared components in `web/src/components` (`Card`, `Badge`, `EmptyState`, `Breadcrumb`, `Field`, `Tabs`, `Tooltip`, `HoverCard`, `Dialog`, `ConfirmDialog`, `Drawer`, `StatTile`, `Gauge`, `Sparkline`/`TimeChart`, `DataTable`, `TreeRow`, `CoreHeatGrid`, `JobProgress`) plus the existing `Skeleton`, `LoadError` and `Toast`/`ToastProvider`, all reusing `useFocusTrap` where a dialog is involved. A barrel `index.ts` exports them. Typed props, tokens only (`--y-*`), and a smoke test file (`components.test.tsx`, 17 cases) on top of the existing unit tests. **Migration started:** `ShareFolder`, the Add-ons modals (store detail, import, logs), the terminal recordings panel and the step-up dialog now render through the shared `Dialog`; the audit table and the add-on store ports table use the shared `DataTable`. The duplicated backdrop/modal/overlay CSS (`modalBackdrop`, `modal`, `recModal`, `StepUp` overlay/dialog) was removed. **Migration finished 2026-12-14:** the Files, Access and Alerts tables render through `DataTable` (with `minWidth`, a row class and per-column classes for the checkbox, the actions and the alert text), the System page shows its six facts as a definition list instead of a one-row table, and the file viewer, the VM console and the command palette use `Dialog` — which gained a caller header, a `top` placement and a `bare` panel for a dialog that brings its own layout. Their own backdrop, Escape handler and focus trap are gone. The jobs tray and the System page use `Badge` for a state. **Finished 2026-12-16:** the status pills of Repo-Papers (list, library tags and sources), Add-ons, Sharing (drift and SMB status), Disks (SMART and pool health), VMs, Dashboard (connection indicator), Alerts (dashboard card and page), Security (TOTP, flagged passkey, remote checks) and Audit (result) render through `Badge`; `Badge` forwards span attributes (`role`, `title`). Every form field on the app pages and the auth screens renders through `Field`, which now carries the input/select/textarea styles and accepts `style`; the checkbox toggles of Access and Add-ons use the 32 px check label. The per-page `.pill`, `.ok`, `.warn`, `.fail`, `.field`, `.pillToggle`, `.info` and dashboard status-dot CSS was removed from `Page.module.css` and `Dashboard.module.css`; `ConfirmDialog` uses `Field` too.
- Acceptance: no page defines its own table or dialog ✅; no page defines its own pill ✅ (2026-12-16); every page form uses `Field` ✅; the CSS modules shrink to tokens + layout (the duplicated backdrop/modal/overlay/table/pill/field CSS is gone); visual review of all pages not done on this tree.

**A-14 · Code splitting and budgets (A-E01)** · effort S–M · **done 2026-12-12**
- Lazy-route every page except the dashboard and the shell; warm the chunk on link hover.
- Acceptance: initial JS ≤ 150 kB gz (it is 176.5 kB today); each page chunk ≤ 150 kB gz; a CI size check (parse the `vite build` output) fails over budget.
- **Shipped:** every page except the dashboard is lazy (13 routes), the QR encoder loads on demand, and `npm run size` (`scripts/check-bundle.mjs`) runs in the `web` job with a 150 kB gz initial budget and 400 kB per chunk. **Measured:** initial 176.87 → **143.65 kB gz**, CSS 7.78 → 6.65 kB gz; the largest page chunk is Files at 6.92 kB gz, xterm is its own 68.20 kB gz chunk. **Not shipped:** warming a chunk on link hover.

**A-15 · i18n (A-I07, A-E08)** · effort M · **partly done 2026-12-14; A-E08 closed 2026-12-16, i18next still deliberately not adopted**
- Move to i18next with one namespace per module, ICU plurals, `Intl` for numbers/dates/units; lazy-load the inactive language; remove hardcoded English; add a key-parity + missing-key CI check (the existing `i18n.test.ts` compares `en`/`it`, keep it as the gate).
- **Shipped 2026-12-14:** plural forms through `Intl.PluralRules` (`files.lines` / `files.lines_one`, “1 riga” and “3 righe” from one call), and `scripts/check-i18n.mjs` inside `npm run lint`: it fails when a `t("…")` literal has no key and when `en.ts` and `it.ts` disagree (it found a real missing key, `nav.sharing`, on the first run). **Not adopted: i18next.** i18next core is about 12 kB gzip and every one of the ~900 call sites uses a synchronous `t()`; the hand-rolled dictionary gives a compile-time key union, `Intl.PluralRules` and one chunk per language. The exception is recorded in [UI-DESIGN](UI-DESIGN.md) §5.
- **Shipped 2026-12-16 (A-E08):** each dictionary is a dynamic import (`web/src/i18n/index.tsx`); `main.tsx` awaits `initI18n()` before the first render so an Italian user never sees English, and `setLang()` downloads the other dictionary only when the user switches. `LANGS` carries the two native labels statically. Initial chunk 118.4 kB gz; `en` 13.7 kB gz and `it` 14.7 kB gz as separate chunks; only the active one is fetched (Playwright case).
- Acceptance: `LANG=it` shows no English sentence on the 14 pages ⚠️ not measured page by page (A-I16 lists the remaining literals); a new key without a translation fails CI ✅ (`check-i18n.mjs`); switching language fetches only the other dictionary ✅

**A-16 · Loading, empty and error states (A-E11)** · effort S–M · **done 2026-12-13**
- `Skeleton` on every data card and table, reserved heights, a single error surface per page (problem title + retry), and a toast when a job finishes.
- **Shipped:** `web/src/components/Skeleton.tsx` (`Skeleton` bars with `lines` and `tall`, `SkeletonTable` with `rows`/`cols`, a screen-reader label, reserved height, no animation under `prefers-reduced-motion`) and its use on Access, Files, Disks, Sharing, VMs, Add-ons, Repo-Papers, System, Audit, Alerts, Security, the Repo-Papers library, the auth gate and the route fallback. **Also shipped (second half of the item):** `web/src/components/LoadError.tsx` (the error line plus a “Try again” that re-runs the same query) on 12 pages and 15 error lines, and `web/src/components/Toast.tsx` (`ToastProvider` with a polite live region, at most four messages, 6 s for a success and 10 s for a failure) mounted in `App`; `JobsTray` announces a job that moved from queued or running to done, failed or cancelled, and the first list only records state so opening a page does not replay history.
- Acceptance: throttled network shows structure, not a blank page; no page prints a bare “Loading…”.

**A-17 · Accessibility (A-M11)** · effort M · **done 2026-12-13**
- Fix the axe findings, focus trap and restore in dialogs and the drawer, table headers and captions, contrast in the three presets, 32 px minimum hit areas, `prefers-reduced-motion`.
- **Shipped, automated half:** `web/e2e/a11y.spec.ts` (axe-core 4.14, 14 pages × dark and light, serious and critical only) and the fixes it found — the light preset foreground tokens (`accent` `#0078b0` → `#006ba0`, `success` `#1a7f37` → `#176f30`, `warning` `#9a6700` → `#8a5c00`, plus `tokens.css`), the dark preset button label (`accentContrast` white → `#0b1116`, 3.35:1 → 5.66:1), the palette button label (`Search pages ⌘K`), the Repo-Papers tab strip (the actions moved out of the `tablist`) and the terminal tab strip (a `group` of toggle buttons, because each tab carries its own close button and a `tablist` may hold tabs only).
- **Shipped, manual half:** `web/e2e/keyboard.spec.ts` walks six pages with Tab and fails when a visible, enabled control is never reached; `web/src/lib/useFocusTrap.ts` (unit-tested in `useFocusTrap.test.tsx`) keeps Tab and Shift+Tab inside the seven dialogs, focuses the first control and gives the focus back on close; every control touched by the pass is at least 32 px (row actions 26 → 32, crumbs 26, chips 28, terminal and toast close buttons 24, top-bar selects and buttons 24–31, checkboxes are an 18 px box inside a 32 px label).
- Acceptance: axe clean (serious/critical) on every page × 2 themes ✅; keyboard-only pass of files, disks, add-ons and settings ✅ (6 pages, 8 tests).

**A-24 · Test speed (A-E13, A-I15)** · effort XS · **done 2026-12-12**
- Set `pool: 'vmThreads'` (or `isolate: false`) in `web/vitest.config.ts` and create `userEvent` once in `web/src/test/setup.ts`.
- Acceptance: `npm test` still 84/84 in under 20 s on the same machine.
- **Shipped:** `pool: "vmThreads"`; **31 s → 8.5 s** wall time, 84/84 (86/86 with the two new alert tests). `isolate: false` was measured too (49 s and many failures: module state leaks between files) and rejected. One test changed as a consequence: `window.location` cannot be stubbed in a VM context, so the app's hard navigation is now `lib/navigate.ts` and the test mocks that.

#### Wave 4 — architecture and hygiene (continuous)

**A-18 · Split `internal/api` (A-E05)** · effort M · **done (verified 2026-12-13)**
- Group by module, keep `server.go` as wiring only, move host facts and console tickets into their own files/packages; add handler tests with the existing `helpers_test.go` fixtures.
- **Measured:** 11 388 lines in 57 files; the largest is `factors_flow_test.go` at 540 lines and no file passes 600; `server.go` is 224 lines and holds only `Options`, `Server`, the `register*` calls and the middleware chain. The split happened while the modules landed; this row records that the acceptance criteria hold.
- Acceptance: no file over ~600 lines ✅ 540; `server.go` under 250 ✅ 224; the route table unchanged (117 paths) ✅ no route was added or removed here.

**A-19 · Single status source (A-E06, A-E12)** · effort S · **done 2026-12-13**
- `docs/status.yaml` (area, phase, percent, blockers) generated into README/ROADMAP tables by `make docs`; `nav.ts` phase numbers derived or removed.
- **Shipped:** `docs/status.yaml` (areas, percentage, measured basis, overall, features, 1.0 gate), `scripts/gen-status/main.go` (`make status` writes, `make status-check` verifies) and the `status:begin`/`status:end` blocks in `README.md` and `docs/ROADMAP.md`. `make docs` now runs the check first, and the CI `go` job fails on a stale table. `nav.ts` lost its phase numbers in the 2026-12-12 pass.
- Acceptance: one edit changes every status table; a CI check fails when a generated table is out of date.

**A-20 · Event stream (A-M09, A-E03)** · effort M–L · **done 2026-12-16**
- `/ws/events` with topics (`job`, `alert`, `addon`, `drift`); replace the ten polling loops one module per PR, keep polling as the fallback.
- **Shipped 2026-12-14:** `internal/events` and `GET /ws/events` (session, per-account connection limit, session re-check every 30 s, `hello` and `dropped` frames); `jobs.Service` announces queued, running, progress and terminal states, and the alert handlers announce a check, an ack and a silence. `JobsTray` and the Alerts page re-read on a frame; every other poll stays.
- **Finished 2026-12-16:** every one of the ten loops is wired to the stream: jobs tray and jobs card (`job`), snapshot job (`job`), alerts page and dashboard card (`alert`), add-ons in the page and sidebar (`addon`), system info in the shell and System page, metric catalog, VMs and terminal sessions (all topics). The add-on handlers publish `addon` and the share handlers publish `drift`; `docs/API.md` now lists all four topics as published. `web/src/lib/events.ts` shares one socket per topic set per tab with reference counting (the server allows 8 WebSocket connections per account, so one socket per component would not scale) and `useEventsConnected` reports whether it is open: every query keeps its old interval only as a fallback while the socket is closed, so an idle tab waits for a frame instead of polling.
- Acceptance: a job started in one tab appears in the tray of a second tab within 1 s ✅ by design and in the Go test (the frame is pushed, not polled) — not measured in a browser on this tree; the request count of an idle tab drops to the WebSocket ping ✅ by construction (the poll intervals are `false` while `useEventsConnected` is true; the dashboard keeps its own `/ws/metrics` socket) — not measured in a browser on this tree.

**A-21 · Contract tests (A-M10)** · effort M · **done 2026-12-13**
- Middleware in `internal/api` that validates JSON responses against the embedded OpenAPI schemas in tests; run it over the handler test suite.
- **Shipped:** `internal/api/contract_test.go` loads `api/openapi.yaml` (paths are relative to the `/api/v1` server base), matches the request path against the templates, picks the schema of the actual status code (`200`, `4XX`, `default`) and checks the body: `$ref`, `type`, `required`, `properties`, `items`, `additionalProperties: false`, `enum`, `oneOf`/`anyOf`/`allOf`. It wraps the real router of the auth fixture, so auth, CSRF, gzip and the headers are in the path. `TestContractRejectsAnIncompleteBody` drops each required field of `SystemInfo` in turn and expects a failure, and `TestPathTemplateMatching` covers the matcher.
- Acceptance: a handler that drops a required field fails the suite, not the client.

### A.7 Documentation that was false at the audit

These were the findings of the audit; the corrections were made on 2026-12-12 (A-05, see [A.9](#a9-second-pass-2026-12-12-evening) for what each row became). One row stays open: the UI-DESIGN §6 / TESTING performance promises, which cannot be closed before the checks themselves run.

| File | Statement | Reality |
|---|---|---|
| `README.md` “Try it now” | the remaining gaps are “SMART test jobs, dataset/snapshot CRUD, add-on UI proxy, job registry” | dataset and snapshot CRUD shipped in Item 6 (2026-12-06) and the job registry exists (`internal/jobs`, `GET /jobs`); the true gaps are SMART tests, pool replace/import, the add-on proxy and `/ws/events` |
| `docs/DATA-MODEL.md:24` | “No `snapshot_policies` table: dataset snapshots are not implemented.” | the table is defined at line 99 of the same file, and migrations `0014_snapshots.sql` / `0016_rp_source_state` exist |
| `docs/tutorial/05-sections-tour.md:56` | “Replace/export are not implemented yet.” | export shipped (`POST /storage/pools/{name}/export`); only replace is missing |
| `docs/tutorial/05-sections-tour.md:57` | “dataset CRUD, quotas, snapshot policies and rollback are not implemented.” | all shipped in Item 6 |
| `docs/API.md:209` | “`GET /repopapers/items/{id}/score` · PATCH `/repopapers/sources` — not implemented” | `PATCH /repopapers/sources` is registered in `internal/api/repopapers_handlers.go` and shipped 2026-12-08 |
| `docs/UI-DESIGN.md` §3 | component inventory in `web/src/components`, each with a Storybook story | no `web/src/components`, no `.storybook` |
| `docs/UI-DESIGN.md` §1 | `g d` / `g f` / `g k` / `g t` shortcuts and `?` help | only `Ctrl/Cmd-K` exists (`CommandPalette.tsx`) |
| `docs/UI-DESIGN.md` §3, §6 | `DataTable` (virtualised), `Toast`, `Skeleton`, uPlot charts, Lighthouse ≥ 90 | no virtualised table, no toast, no skeleton, charts are hand-rolled SVG, no Lighthouse run |
| `docs/TESTING.md` §1 | axe-core in Playwright, k6, Lighthouse CI | none of the three runs, and Playwright itself does not run in CI (TD-043) |
| `docs/DEVELOPMENT.md`, `docs/TESTING.md` | the documented `npm ci` / `make test` sequence is green | it is green since 2026-12-12 (`npm ci`, `lint`, `test`, `build`, generated-client diff); the claim was false from 2026-12-11 to 2026-12-12 (A-M16, A-I14) |
| `web/src/shell/nav.ts` | phase numbers 9/4/9 for shipped pages | VMs, Access and Audit are implemented |
| `docs/API.md`, `docs/ARCHITECTURE.md`, `docs/engineering/TECH-DEBT.md` | 11 tables have rows with a different cell count | an unescaped pipe inside a code span breaks the row in rendered Markdown; every pipe in a cell must be escaped (A.1 of this audit shows the escaped form) |

### A.8 Re-audit triggers

Run this audit again when: wave 0 is merged (expect every gate green), the VM lab is green (expect ≥ 85 % on the gate), a new module is added, the front-end platform changes (A-13/A-14), or before the 1.0 tag. Keep the scorecard method: build + vet + lint + tests + coverage + bundle + contract diff + one browser pass, and run it on a clean `node_modules` so an install break cannot hide.

### A.9 Second pass, 2026-12-12 (evening)

Work done after the audit above, on the same tree. Every line was verified with the command in it; nothing needs the VM lab.

| Item | What changed | Evidence |
|---|---|---|
| A-M16, A-22 | `@vitejs/plugin-react` `^5.2.0`, `@eslint/js` `^9.39.5`, lockfile regenerated without `--legacy-peer-deps` | `npm ci --ignore-scripts` exit 0 from a clean `node_modules` |
| A-I14, A-23 | The 20 findings of `eslint-plugin-react-hooks` 7.1.1 fixed in the code (3 `refs`, 17 `set-state-in-effect`); no rule downgraded, no new `eslint-disable` | `npm run lint` exit 0 |
| A-M13, A-09 | New `/alerts` page and sidebar entry: history, state/severity/rule filters, resolution duration, acknowledger, admin actions. New strings in `en` and `it`, 2 new tests | `npm run test` 86/86; `AlertsPage.test.tsx` |
| A-M12, A-11 (part) | Terminal key bar below the tab strip on screens under 900 px; `TerminalView` exposes `sendRef` | `TerminalPage.tsx`, `TerminalPage.module.css` |
| A-E01, A-14 | Every page except the dashboard is now a lazy route; the QR encoder loads on demand; **initial JS 176.87 → 143.65 kB gz**, initial CSS 7.78 → 6.65 kB gz; `npm run size` (`scripts/check-bundle.mjs`, 150 kB gz initial budget) added to the `web` CI job | `npm run build && npm run size` |
| A-E13, A-I15 | `pool: "vmThreads"`; **31 s → 8.5 s** for the suite; one test had to stop stubbing `window.location` (impossible in a VM context) and the app's single hard navigation moved to `lib/navigate.ts` | `npm test` |
| A-I03 (part) | `internal/journal` 0 % → **100 %**: unit allow-list, line bounds, demo tail, helper call and helper error | `go test -cover ./internal/journal` |
| A-E12 | `nav.ts` no longer carries phase numbers (they were stale), and `Placeholder` is translated instead of printing English | `web/src/shell/nav.ts`, `web/src/pages/Placeholder.tsx` |
| A-05 | Every false statement of A.7 corrected in README, DATA-MODEL, API, UI-DESIGN, TESTING, DEVELOPMENT (`make deb` was described as planned), the tutorial tour, `docs/modules/health.md` and the tutorial index; the tutorial is now linked from both READMEs and has a “where to read next” table; three broken image/anchor links and the table-cell counts fixed | `grep` for the old sentences; a relative-link and cell-count script over the Markdown |

Still open after this pass, in the order the plan gives: A-01 (VM lab), A-02 (coverage gates and security-path tests), A-03 (Playwright and axe in CI), A-04 (release path), A-06…A-08 (add-on proxy, storage completion, VMs), A-13 (component library), A-15…A-17 (i18n, loading states, accessibility), A-18…A-21 (architecture, status source, events, contracts).

**Re-measured scorecard after the pass:** Frontend platform 60 → 70 % (routes are split and guarded by a budget, tests are fast; still no component library), UX and accessibility 58 → 62 % (Alerts page, key bar on phones; no skeletons, no axe run), Tests and QA 55 → 57 % (journal covered, suite faster; coverage gate still missing), Documentation 86 → 90 % (the false statements are gone; performance promises and pipe escaping stay). **Overall 75 %. Feature work 76 %. The 1.0 gate stays at ~55 %**: it depends on the lab and the release path.

### A.10 Third pass, 2026-12-13

Three plan items that need no real host, and the horizontal scroll that was left on the Access page.

| Item | What changed | Evidence |
|---|---|---|
| A-M10, A-21 | Contract tests: `internal/api/contract_test.go` validates the JSON the router returns against `api/openapi.yaml` (paths relative to the `/api/v1` server base, schema of the real status code, `$ref`/`type`/`required`/`properties`/`items`/`additionalProperties`/`enum`/`oneOf`), with a negative test that drops each required field | `go test ./internal/api -run Contract` — 11 responses checked, no violation |
| A-E06, A-19 | `docs/status.yaml` is the single source for the scorecard; `make status` renders the README summary and the ROADMAP table, `make status-check` fails on a stale block (CI `go` job) | `make status && make status-check` exit 0 |
| A-E11, A-16 (part) | `web/src/components/Skeleton.tsx`: bars and table rows with a reserved height and a screen-reader label, used on 13 pages instead of the bare loading text; no animation under `prefers-reduced-motion` | `npm run build`; a 2.5 s delayed `/api/v1/access` shows the bars, then the cards |
| scroll | `.page > *` and `.card > *` get `min-width: 0`: a grid item could not shrink under the width of the longest `<select>` option and pushed the Access page 7 px sideways at 1024 px | 0 px of horizontal scroll on 11 pages at 1024 px (document, `main` and `.page`) |

**Scorecard after this pass:** Core platform 82 → 84 % (the contract is enforced), UX 62 → 66 % (loading skeletons; still no axe run), Tests and QA 57 → 60 % (contract tests; coverage gate still missing), Documentation 90 → 91 %. **Overall 76 %. Feature work 76 %. The 1.0 gate stays at ~55 %**, because it still depends on the lab and the release path. The table in [A.2](#a2-scorecard) is generated from `docs/status.yaml`.

Still open, in the order the plan gives: A-01 (VM lab), A-02 (coverage gates and security-path tests), A-04 (release path), A-06…A-08 (add-on proxy, storage completion, VMs), A-13 (component library), A-15 (i18next), the keyboard pass and dialog focus trap of A-17, and A-20 (`/ws/events`).

### A.11 Fourth pass, 2026-12-13 (evening)

The two halves A-16 still listed as open, plus the accessibility and browser gates that had never run.

| Item | What changed | Evidence |
|---|---|---|
| A-16 | `web/src/components/LoadError.tsx`: the per-card error line plus a **Try again** that re-runs the same query, on 12 pages and 15 error lines (a mutation error keeps its button-less line). `web/src/components/Toast.tsx`: `ToastProvider` in `App`, a polite live region, four messages at most, 6 s for a success and 10 s for a failure, no empty region when there is nothing to say; `JobsTray` announces queued/running → done/failed/cancelled and the first list only records state | `Toast.test.tsx` (2 tests), `npm test` 88/88 in 9.2 s |
| A-M11, A-17 (part) | `web/e2e/a11y.spec.ts`: axe-core 4.14 injected from the dev dependency, 14 pages × dark and light preset, fails on serious and critical. The 32 findings of the first run are fixed: light preset foreground tokens moved to 4.5:1 or more on surface-2 (`accent` `#006ba0`, `success` `#176f30`, `warning` `#8a5c00`, also in `tokens.css`), the dark preset button label is dark on `#0095d5` (3.35 → 5.66:1), the palette button label contains its visible `⌘K`, the Repo-Papers actions left the `tablist`, and the terminal tab strip is a `group` of toggle buttons because each tab carries a close button | `npx playwright test a11y` — 2/2, 28 scans, no serious or critical finding |
| A-I06, A-03 | New `web-e2e` CI job: build the UI and the daemon, wait for `/healthz`, `npx playwright install --with-deps chromium`, `npm run test:e2e`, daemon log on failure | 10/10 together locally (8 smoke + 2 axe, 22 s) against `yubeosd --demo`; the job itself has not run on GitHub yet |
| A-18 | The split is verified rather than changed: 57 files, largest 540 lines, `server.go` 224 lines and only wiring | `wc -l internal/api/*.go` |
| smoke fix | The palette case pressed `Ctrl+K` before the shell had mounted its listener, so it waited 30 s for a dialog that never opened; it now waits for the dashboard heading first | `npx playwright test smoke` 8/8 |

**Scorecard after this pass:** UX and accessibility 66 → 72 % (axe clean on 28 scans, toast and retry everywhere; the keyboard pass is still missing), Tests and QA 60 → 64 % (the browser suite and the scan run in CI), Frontend platform 70 → 72 % (three shared components). **Overall 77 %. Feature work 76 %. The 1.0 gate 58 %**, because the lab and the release path are still untouched. The table in [A.2](#a2-scorecard) is generated from `docs/status.yaml`.

Still open: A-01 (VM lab), A-02 (coverage gates and security-path tests), A-04 (release path), A-06…A-08, A-13 (component library), A-15 (i18next), A-20 (`/ws/events`).

### A.12 Fifth pass, 2026-12-13 (night)

The manual half of A-17, made repeatable so it cannot regress.

| Item | What changed | Evidence |
|---|---|---|
| keyboard pass | `web/e2e/keyboard.spec.ts`: six pages (`/files`, `/disks`, `/addons`, `/settings/access`, `/settings/security`, `/settings/system`) walked with Tab; the first stop must be the skip link, every visible and enabled control must be reached, and disabled controls are skipped on purpose | `npx playwright test keyboard` — 8/8 |
| focus trap | `web/src/lib/useFocusTrap.ts`: Tab and Shift+Tab wrap inside the dialog, a focus that starts outside is pulled back, the first control takes the focus on open and the opener gets it back on close. Applied to the File Viewer, Share folder, Recordings, Add-ons (store detail, compose import, logs), step-up, VM console and command palette. Escape stays with each dialog, not with the hook | `useFocusTrap.test.tsx` (2 cases); the Files dialog case in the keyboard spec |
| hit areas | 32 px minimum on the controls the pass found under it: row actions 26 → 32, crumbs 26, chips 28, terminal and toast close 24, Jobs tray trigger 24 and close, top-bar selects 31 and the palette and sign-out buttons 25–26, file and folder names 20, checkboxes 13 | a one-off Playwright measurement: 0 controls under 32 px on the seven pages |

**Scorecard after this pass:** UX and accessibility 72 → 78 % (axe clean, keyboard pass and focus trap in CI, every target ≥ 32 px), Tests and QA 64 → 66 % (8 more browser cases). **Overall 78 %. Feature work 76 %. The 1.0 gate 60 %** — still the lab and the release path. The table in [A.2](#a2-scorecard) is generated from `docs/status.yaml`.

### A.13 Sixth pass, 2026-12-14

The real-host report, the end of the component migration, the coverage gate, the i18n plurals and the event stream.

| Item | What changed | Evidence |
|---|---|---|
| lab script | `test/lab/run-linux.sh` + `make lab` run every check that needs root, systemd, `useradd`, libvirt, ZFS, Samba or Docker, never stop at the first failure and write `report.md` (OK/FAIL/SKIP, duration, reason) with the raw log of every step; `docs/TESTING.md` §6 documents it | `make lab` on this build machine: **9 OK, 0 FAIL, 6 SKIP** — auth smoke, VM smoke, `systemd-analyze`, package lifecycle, browser and Playwright skipped with their reason (no root, no systemd, no `/dev/kvm`) |
| A-13 | Files, Access and Alerts use `DataTable` (minimum width, row class, per-column classes); System shows a definition list; File Viewer, VM console and command palette use `Dialog` (new `header`, `top` and `bare`); jobs-tray state uses `Badge`; their own backdrop/Escape/focus-trap code and CSS are gone | `npm run typecheck`, `npm run lint`, `npm test` 112/112, `npm run build` + `npm run size` (initial 146.0 kB gz of 150) |
| A-02 | `make coverage` is a ratchet against `coverage-baseline.txt` and the CI `go` job runs it instead of printing the number; `internal/metrics` parser fixtures | total **66.4 %** (floor 66.4), `internal/metrics` **58.0 %** (was 13.8) |
| A-02 (finish) | table tests for the auth factors, trusted devices and sessions, for the `vm.*` helper family and for the storage, repo-papers and files route families; floors raised | total **71.6 %**, `auth` **89.7 %**, `api` **66.9 %**, `privd` **73.6 %** — every 1.0 target met |
| A-15 | `t()` selects the plural form with `Intl.PluralRules`; `scripts/check-i18n.mjs` runs in `npm run lint` and fails on a missing key or a dictionary mismatch; i18next rejected, with the bundle measurement written in UI-DESIGN §5 | `node scripts/check-i18n.mjs` — 900 keys in both files, every literal resolves; `npm test` 112/112 |
| A-20 | `internal/events` hub and `GET /ws/events?topics=…`; the job registry and the alert handlers publish; `JobsTray` and the Alerts page re-read on a frame and keep their poll as the fallback | `go test ./internal/events ./internal/api -run Events` 8/8; `web/src/lib/events.test.tsx` 4/4 |

**Scorecard after this pass:** Core platform 84 → 86 % (the event stream exists), Frontend platform 76 → 80 % (every table and dialog is shared), Tests and QA 66 → 70 % (the coverage figure is enforced), Documentation 91 → 92 % (the report script). **Overall 80 %. Feature work 78 %. The 1.0 gate 62 %** — coverage is enforced but still under its target, and the lab, the release path and the real ZFS/Samba/Docker runs are untouched. The table in [A.2](#a2-scorecard) is generated from `docs/status.yaml`.

**Still open:** A-01 (VM lab), A-04 (release path), A-06…A-08, the status pills and form controls of A-13, the lazy language and i18next of A-15 (documented exception), the remaining eight polling loops of A-20, and A-E07/A-E10 (one API client, labelled row actions).

### A.14 Seventh pass, 2026-12-15

The coverage targets of A-02, reached with tests only.

| Item | What changed | Evidence |
|---|---|---|
| A-02 | `internal/auth` gained tests for the second factors (TOTP, recovery codes, passkeys), trusted devices, sessions and the health counters; `internal/privd` covers the `vm.*` methods against a fake `virsh`/`qemu-img` and scratch directories; `internal/api` covers the Disk Manager, Repo-Papers and File Explorer route families | `make coverage`: total **71.6 %**, `auth` **89.7 %**, `api` **66.9 %**, `privd` **73.6 %**; floors raised in `coverage-baseline.txt` |
| testability | `vmDiskDir`, `vmISODir` and `addonsDir` are variables instead of constants, so a test can point them at a temporary directory; the helper still uses the fixed paths | `go vet`, `gofmt`, the full `-race` suite |

**Scorecard after this pass:** Auth & security 78 → 80 % (the factor and device paths are tested), Tests and QA 66 → 74 % (every coverage target met and enforced). **Overall 81 %. Feature work 78 %. The 1.0 gate 64 %** — the lab, the release path and the real ZFS/Samba/Docker runs are still untouched.

### A.15 Eighth pass, 2026-12-16

The polling replacement, the end of the component library and a paged app store.

| Item | What changed | Evidence |
|---|---|---|
| A-20 | the add-on handlers publish `addon` and the share handlers publish `drift`; one shared `/ws/events` socket per topic set per tab, `useEventsConnected` keeps polling only as the fallback when the socket is closed; all ten loops wired: jobs tray, jobs card, snapshot job, alerts page and dashboard card, add-ons page and sidebar, system info (shell and System page), metric catalog, VMs, terminal sessions | `go test ./internal/api ./internal/events` (`TestAddonActionsPublishAddonTopic`, `TestShareChangesPublishDriftTopic`, the existing event tests); `web/src/lib/events.test.tsx` 5/5; `npm run typecheck`, `npm run lint`, `npm test` 114/114 |
| A-13 | the eight remaining pages, Alerts and the SMB card draw statuses with `Badge`; every page and auth form uses `Field` (control styles moved into `Field.module.css`); the per-page pill/field CSS is gone | `npm run typecheck`, `npm run lint`, `npm test` 114/114 |
| A-E04 | the app store shows 24 cards per page with Previous/Next and a page counter; a card icon is requested only when it approaches the viewport (`IntersectionObserver`) | `web/src/pages/Addons.test.tsx` (new paging and lazy-icon case); `npm run build` + `npm run size` (initial 146.9 kB gz of 150) |

**Scorecard after this pass:** Core platform 84 → 86 % (all four event topics are published and every poll follows the stream), Frontend platform 76 → 78 % (every form uses `Field`, every status pill is `Badge`, the store is paged), Tests and QA 74 % (114 web tests, five more Go cases). **Overall 82 %. Feature work 78 %. The 1.0 gate 64 %** — the VM lab, the release path and the real ZFS/Samba/Docker runs are still untouched. The table in [A.2](#a2-scorecard) is generated from `docs/status.yaml`.

**Still open:** A-01 (VM lab), A-04 (release path), A-06…A-08, the lazy language and i18next of A-15 (documented exception), and A-E07/A-E10 (one API client, labelled row actions).

### A.16 Ninth pass, 2026-12-16

The last two front-end inefficiencies, the OpenAPI contracts they exposed and a full rewrite/verification of the docs and UI.

| Item | What changed | Evidence |
|---|---|---|
| A-E07 | `web/src/lib/api.ts` reduced to transport; new `web/src/lib/client.ts` holds every endpoint function, with request, response and query types derived from `api.gen.ts` (`ApiResult`, `ApiInput`, `Schema`, `auditFilters` from `paths["/audit"]["get"]["parameters"]["query"]`); the 34 UI imports moved to `client.ts` (`RequireAuth`, auth messages and `api.test.ts` keep the transport); `webauthn.ts` returns the shared `Json` type | `npm run typecheck`, `npm run lint`, `npm test` 116/116 |
| OpenAPI contracts | while tightening the client types, 12 response schemas that disagreed with the handlers were corrected: `updateShare` → `Share`, `updateTopic` → `Topic`, `addonAction` → oneOf `AddonManifest`/`{id, action}`, `refreshRepoPapers` → `{ok, error?, sources?}` with new `RepoPaperSources`, `/terminal/recordings` → `{enabled, items[]}` (camera, size, duration, startedAt), `PATCH`/`GET /repopapers/sources` → `items` of `RepoPaperSource`, `/auth/2fa/verify` → `Me`, `/auth/password` and `/auth/setup` → `204`, `renameDataset` → `{dataset}`, `rollbackSnapshot` → `{dataset, snapshot}`, `vmAction` → `{name, action}`; regenerated `api.gen.ts` | `python3 scripts/validate-schemas.py` (117 paths, 583 refs), `go test ./internal/api ./internal/events` (contract tests included) |
| A-E10 | new shared `Menu` component and CSS module (exported from the barrel); `FilesPage` row actions are a labelled `Actions ▾` menu with full keyboard support; `.iconButton` removed from `Page.module.css`; tests in `components.test.tsx` (18 cases total) and `FilesPage.test.tsx` (2 menu cases); e2e `smoke.spec.ts` and `keyboard.spec.ts` updated, new keyboard case for the row menu | `npm run typecheck`, `npm run lint`, `npm test` 116/116, `npm run build` + `npm run size` (initial 146.4 kB gz of 150, 19 chunks in budget) |
| UI verification | Playwright against the demo daemon built from this tree: 19/19 (2 axe scans on 14 pages × 2 themes, 6 page Tab walks + row menu + dialog trap + palette, 8 smoke) and a manual check of the open row menu at 1280 px and 390 px (menu fits the viewport) | `YUBEOS_URL=http://127.0.0.1:8443 npx playwright test` — 19 passed (36.1 s) |
| docs review | full pass over README(s), CHANGELOG, API, ARCHITECTURE, SECURITY, AUTHENTICATION, DEPLOYMENT, RELEASE, DEVELOPMENT, TESTING, UI-DESIGN, status.yaml, module specs and tutorial: corrected statements that were false after stage 3 of the file worker (`API`, `ARCHITECTURE`, `SECURITY`, `tutorial/05`), the job registry/`/ws/events`/contract-test descriptions (`API`, `ARCHITECTURE`, `modules/addons`), the unified client and labelled row menu (`UI-DESIGN`, `modules/files`, `status.yaml`), test counts (116 web, 19 e2e), the tutorial install snippet and make-target descriptions, and closed TD-043 in the register | `make status && make status-check`; `make docs` link/anchor check |

**Scorecard after this pass:** Frontend platform 78 → 80 % (one endpoint facade with generated types, `Menu` in the library), UX and accessibility 78 → 80 % (labelled row actions with keyboard support), Tests and QA 74 → 77 % (116 web tests, 19 browser cases), Documentation 91 → 92 % (full review pass). **Overall 83 %. Feature work 79 %. The 1.0 gate 64 %** — the VM lab, the release path and the real ZFS/Samba/Docker runs are still untouched. The table in [A.2](#a2-scorecard) is generated from `docs/status.yaml`.

**Still open:** A-01 (VM lab), A-04 (release path), A-06…A-08, the lazy language and i18next of A-15 (documented exception).

### A.17 Tenth pass, 2026-12-16 — audit and improvement plan

Scope: code, architecture, UI and UX on this tree after A-E08/A-E09. The scorecard in [A.2](#a2-scorecard) is regenerated from `docs/status.yaml`; the old A.3–A.7 lists stay as the 2026-12-12 baseline, and this section is the current gap list and plan.

#### A.17.1 Evidence

| Check | Result |
|---|---|
| `npm run typecheck` | ✅ exit 0 (strict TS, including tests) |
| `npm run lint` | ✅ exit 0; `no-raw-colors: ok`; `i18n: 902 keys in en and it, every t("…") literal resolves` |
| `npm test` | ✅ 31 files, **120/120** in 10.68 s |
| `npm run build` + `npm run size` | ✅ **21 chunks** in budget; initial `index-*.js` **118.4 kB gz** of 150; `en-*.js` 13.7 kB gz, `it-*.js` 14.7 kB gz; `xterm` 67.9 kB gz |
| Playwright against the demo built from this tree | ✅ **21/21** in 34.4 s: 9 smoke, 2 axe scans (14 pages × 2 themes), 10 keyboard; includes the language-loading and dashboard reorder cases |
| `make status` / `make status-check` | ✅ generated tables from `docs/status.yaml` |
| Not run in this pass | Full Go `-race` suite and coverage (previous measured 71.6 %, no Go code changed), GitHub CI jobs (never observed), VM lab / 24 h soak, `make docs` with `lychee` (not installed here) |

#### A.17.2 Closed in this pass

| Item | What changed | Tests / evidence |
|---|---|---|
| A-E08 | `web/src/i18n/index.tsx` now loads one dictionary through a dynamic import; `initI18n()` runs before render in `main.tsx`, `setLang()` loads the other language on demand and never rejects (the old language stays active on failure); key type/parity unchanged, `lang.name` keys replaced by static native labels in `LANGS`; tests call `initI18n` in setup. | Unit: `i18n.test.ts` (6 cases: async load/switch, overlapping switches), `prefs.test.tsx` and `SetupPage.test.tsx` await `setLang`; Playwright: `loads only the active language and fetches the other one on switch` (English loads no `it-*.js`; switch loads it); bundle: initial 146.4 → 118.4 kB gz. |
| A-E09 | `web/src/dashboard/live.ts` has `historySeriesFor(devices, showVirtual)`; `DashboardPage` waits for `/metrics/catalog` and passes only the visible card families (`cpu.*` only with a CPU card, `mem.*`, visible `net.<id>.*` or `net.*` when all interfaces are shown, `gpu.*`/`disk.*` only with devices, `sys.*`); hidden virtual interfaces stay out. `MetricsStore.seed` records seeded keys, so the prefill after toggling virtual interfaces fills only new series. | Unit: `dashboard.test.tsx` (selector cases, single request with `net.eth0.*` and no `docker0`, second request with `net.*` after the toggle, idempotent seed); fetch mock supports query routes. |
| A-I20 | Dashboard cards now have Move up/down buttons on a focusable handle plus a Reset layout button; reordering persists through `setLayout`; an `aria-live` region announces moves and reset. | Unit: dashboard render keeps the buttons; Playwright: `dashboard cards can be reordered and reset with the keyboard`. |
| A-E14 | Device partitions are memoized; each card subscribes to the store with `useStoreVersion` and is wrapped in `React.memo`, so frames update cards instead of the whole page; the store skips notifications while `document.hidden` and flushes once on return. | Unit: `dashboard.test.tsx` still renders all cards with live values; hidden-tab behaviour covered by the store guard. |
| A-I16 (partial) | Alert severity options, shell role/demo badge, custom-theme suffix and uptime units are now translated; alert severity and role labels use i18n keys. | `check-i18n.mjs`: 914 keys in both languages; `npm run lint` green. |
| A-I21 (partial) | `setLang()` now returns success/failure; Appearance and PrefsProvider report a failed language chunk with a toast and keep the current language. | Unit: i18n tests unchanged; Appearance flow uses `useToast`. |

#### A.17.3 Current score

**Overall 85 %** (was 84 %), **planned features 81 %** (was 80 %), **1.0 release gate 64 %** (unchanged, dominated by the VM lab). Areas that moved: Dashboard 87 → 89 %, UX/accessibility/i18n 82 → 83 %, Tests & QA 78 → 79 %, Documentation 93 % (unchanged). The release gate cannot rise on this machine: every remaining item in it needs a real systemd/ZFS/Samba/Docker host or a published artifact.

#### A.17.4 What is missing (nothing exists yet)

| ID | Missing | Exact action | Acceptance |
|---|---|---|---|
| A-M01 / A-01 | VM lab runner and nightly real-host suites | Self-hosted Ubuntu 24.04 + ZFS + Samba + Docker + KVM runner; run `make e2e`, `make vm-test`, `make lab`, soak and Playwright nightly; keep logs as artifacts | Every TD marked "VM lab" has a recorded result; S-2/S-3/S-4 have results |
| A-04 / A-M02 | apt repository, signing, upgrade/rollback | Publish `packaging/apt/publish.sh` output from a real host with a key; add key fingerprint to DEPLOYMENT; run clean install, upgrade from the previous tag and rollback on Ubuntu 24.04 and Debian 13 | One transcript per distro; `apt install yubeos=<previous>` restores binary and schema; `doctor` clean |
| A-M04/A-M05 (A-06) | Add-on reverse proxy + SSO, config form, port allocation, live logs, signed catalogue | Per ADR-0018 isolated origin; generated form from manifest schema; port allocator with conflict check; SSE logs; signature verification in the catalogue | Install an add-on with a required value, reach it on its own origin without a second login, stream logs, remove it and lose the route |
| A-M06/A-M07 (A-07) | SMART self-tests, pool replace/import | `smartctl -t short/long` jobs and result parsing; helper intents for replace and import with plan/confirm | A short test started from the UI finishes with a verdict; a pulled mirror disk is replaced and resilvers; an exported pool imports |
| A-M08 (A-08) | VM snapshots, autostart, VNC proxy, extra disks, cloud-init | Snapshot actions through `virsh`, autostart flag, session-bound VNC proxy, extra disks, optional cloud-init | Snapshot → change → revert; autostart survives reboot; console opens from a remote browser without a local tunnel |
| A-M03/A-M15 (A-12) | ACME, HIBP, `auth.mode: pam` | HTTP-01/TLS-ALPN-01 with renewal and cache (S-5); HIBP k-anonymity lookup; either implement PAM or reject the setting in validation | Staging certificate issued and renewed; breached password refused with setting on; no accepted setting is silent |
| A-M14 | Screenshots, demo video, independent security review | Capture every page in light/dark, record a demo, run an external review | Release notes link the artifacts and the review has no open high/critical finding |
| A-M17 | Visual-regression snapshots and mobile viewport browser pass | Playwright visual projects for key pages (dashboard, files, alerts, appearance, login) at 1280×720 and 390×844; axe and keyboard at the mobile viewport; baseline images under `web/e2e/` | CI fails on a layout regression; every page has no horizontal scroll at 390 px; axe clean on both viewports |
| A-M18 | Idempotency and optimistic concurrency on mutations | `Idempotency-Key` on POST actions that can be retried and `ETag`/`If-Match` on mutable resources (outside the file save path that already has an ETag), per `docs/API.md` §1 | Retrying the same request with the same key returns the first result; a stale `If-Match` answers `409`/`412` with no lost update |

Also still missing from the earlier registers: per-rule alert thresholds and silence in Settings (A-09), persisted terminal tab titles (A-11), helper-side step-up ticket (A-I10), and the remaining UI/UX gaps listed below.

#### A.17.5 Incomplete or unproven (exists, needs finishing)

| ID | Finding (measured) | Where / evidence | Exact fix | Acceptance |
|---|---|---|---|---|
| A-I16 | Visible strings bypass i18n: alert severity options show raw `warning`/`critical`; Shell prints raw role `(admin)/(user)` and hardcoded `DEMO`; Appearance appends `" custom"`; uptime renders `d/h/m` in three places; `check-i18n.mjs` checks only `t("…")` literals | `web/src/alerts/AlertsPage.tsx:136-137`, `web/src/shell/Shell.tsx:24,130,151`, `web/src/pages/AppearancePage.tsx` (`startFrom`), `web/src/pages/SystemPage.tsx:40`, `web/src/dashboard/format.ts:62`, `scripts/check-i18n.mjs` | Add keys for severity labels, roles, demo badge, custom suffix and uptime units; one shared `formatUptime(seconds, lang)` using `Intl`/keys; extend the gate to flag literal JSX text and `<option>` labels (allowlist brand/unit tokens) | `LANG=it` walk of 14 pages shows no English sentence; gate fails on a new literal label; one uptime implementation with tests |
| A-I17 | Contract test covers only part of the API: the fixture in `internal/api/contract_test.go` makes 18 requests and validates **11** responses; alerts, audit, SMTP settings and job routes answer in the suite without a schema check | `internal/api/contract_test.go:389-422` | Validate responses in every handler fixture, or add a test that walks every documented operation with a seeded fixture; keep a route allowlist only for intentionally unchecked responses and require checked ≥ documented paths minus allowlist | Every `2xx` JSON response of the router is validated at least once; a dropped required field fails the suite for a non-auth route too; CI prints the covered/total count |
| A-I18 | No upgrade fixtures per migration: `internal/db/db_test.go` tests current schema, backup, rollback, newer schema and duplicates, but not upgrading a database created at every earlier version with data | `internal/db/db_test.go`, `docs/TESTING.md` §2 ("Migrations: upgrade from every previous schema version fixture") | Keep one SQL/dump fixture per version 0001–0016 (or build them by applying subsets of the embedded migrations with seeded rows), upgrade to current and assert rows and constraints survive | A table-driven test passes for all 16 versions with data intact and a pre-migration backup; a broken migration fails it |
| A-I19 | Dashboard primitives duplicate the shared library: `dashboard/widgets.tsx` defines its own `Card`, `Gauge`, `Stat`, `HeatGrid`, `Bar`, `StackedBar`, while `components/` provides `Card`, `Gauge`, `StatTile`, `CoreHeatGrid` | `web/src/dashboard/widgets.tsx` vs `web/src/components/{Card,Gauge,StatTile,CoreHeatGrid}.tsx`; A-13 acceptance says components are shared | Migrate the matching pieces to the shared components (or extract the chart primitives into `components/` with token tests); keep only `LineChart`/stacked bar as dashboard-specific if they stay SVG-only | No semantic duplicate names in `dashboard/widgets.tsx`; `components.test.tsx` covers new pieces; axe + light/dark check on the dashboard |
| A-I20 | Dashboard card reorder is pointer-only: slots use `draggable` and HTML5 drag/drop, with no keyboard path and no reset-to-default action | `web/src/pages/DashboardPage.tsx`; `docs/modules/dashboard.md` line 85; `web/e2e/keyboard.spec.ts` does not cover reorder | Add Move up/down (or Arrow-key reorder) buttons on a focusable drag handle with an `aria-live` announcement, plus a Reset layout button; persist through `setLayout` | Keyboard-only user reorders and resets; order survives reload; new `keyboard.spec.ts` case |
| A-I21 | Language chunk failure is silent: `setLang()` catches the rejected import and keeps the old language with no message; boot failure writes only a hardcoded English line in `main.tsx` | `web/src/i18n/index.tsx` (`setLang`), `web/src/main.tsx` | Show a toast/inline message with Retry when the dictionary fails to load; keep the current language and stored preference; add a Playwright route abort for the `it-*.js` chunk | Blocking the language chunk leaves the UI usable and shows an actionable message; no unhandled rejection |
| A-I03 | Thin Go packages remain: `internal/priv` **22.2 %**, `internal/identity` **34 %**, `internal/backup` **56.3 %**, `internal/shares` **57 %**, `internal/metrics` **58.0 %** | `docs/TESTING.md` §5, `coverage-baseline.txt` | Add table tests for the helper client/identity mapping/backup restore errors/Samba renderer branches and parser fuzz; raise floors as tests land | Each package ≥ 70 % or an explicit exception with reason; ratchet floors raised |

#### A.17.6 Inefficient (costs CPU, bytes or response time)

| ID | Inefficiency | Where / evidence | Better shape | Acceptance |
|---|---|---|---|---|
| A-E14 | Dashboard re-renders the **whole page at 1 Hz**: `DashboardPage` calls `useStoreVersion(store)`; `.filter()` builds new arrays each render, so the `cards` memo and every card node are rebuilt every frame; all SVG polylines and `AlertsPanel` re-render too, and the socket keeps pushing while the tab is hidden | `web/src/pages/DashboardPage.tsx` (`useStoreVersion`, `.filter(...)`, `cards` memo), `web/src/dashboard/live.ts`, `web/src/dashboard/cards.tsx` | Memoize the device partitions; subscribe per card or via a selector so a frame updates only cards whose series changed; batch frames to one commit per animation frame; pause rendering/socket work when `document.hidden` and resume on visibility; `React.memo` cards | Measured chart redraw ≤ 4 ms/frame at 8 series and one commit per frame (UI-DESIGN §6); idle daemon CPU target `< 1 %` on 8 cores with one dashboard; hidden tab makes no visible updates; regression test |
| A-E15 | Showing virtual interfaces re-fetches **all** network history: `historySeriesFor` switches from `net.<id>.*` to `net.*`, the second `/metrics/history` returns every interface again, and `MetricsStore.seed` discards the already seeded keys after download | `web/src/dashboard/live.ts`, `web/src/dashboard/store.ts` | Track requested series keys/patterns; on a selector change request only the newly visible interfaces (`net.<newid>.*`), or cache the history per series; keep the 64-pattern limit in mind | Toggling virtual interfaces makes a delta request with only new interface IDs; no duplicate series in the response; test asserts the second `series` parameter |
| A-E16 | Three uptime formatters with hardcoded units (`Shell.tsx`, `SystemPage.tsx`, `dashboard/format.ts`) | `web/src/shell/Shell.tsx:24`, `web/src/pages/SystemPage.tsx:40`, `web/src/dashboard/format.ts:62` | One shared formatter with locale-aware units/plural handling, used by all three call sites | One implementation; unit tests for `en`/`it` and edge values; no duplicate function in the tree |
| A-E17 | First paint now blocks on the active language chunk: after the A-E08 split, `main.tsx` waits for `initI18n()` and `index.html` has an empty `#root`, so a slow network shows a blank page until the dictionary arrives | `web/src/main.tsx`, `web/index.html` | Put a minimal CSP-safe static loading skeleton (logo/neutral bars, no text that needs translation) in `#root` in `index.html`, replaced on render; or inline the boot shell; measure with throttled network | With a 3 s delay on the dictionary chunk the page shows the static placeholder, not a blank page; no layout shift; e2e/first-paint check |

#### A.17.7 Prioritized plan (detailed, with acceptance)

**Wave 0 — completed in this pass:** A-E08 (lazy active language) and A-E09 (visible-card history). No open work from wave 0.

**Wave 1 — next, no VM lab (about 3–5 developer days; do in this order)**

1. **A-25 · Finish i18n surface and gate (A-I16, A-I21, A-E16)** · effort S. Add the missing keys and one shared uptime formatter; extend `scripts/check-i18n.mjs` to catch literal JSX text/`<option>` labels with a small allowlist; show a retry message when a dictionary chunk fails; add the Playwright blocked-chunk case. Acceptance: `LANG=it` walk of all 14 pages has no English sentence; the gate fails on a new literal label; blocked language chunk leaves the UI usable with a visible retry; `npm test` and `npm run lint` green.
2. **A-26 · Close the test-proof gaps (A-I17, A-I18, A-I03)** · effort M. Extend response contract validation across handler fixtures or add a route walk; add migration upgrade fixtures for versions 0001–0016; raise the thin Go package floors with focused table tests (and parser fuzz where listed). Acceptance: every documented `2xx` JSON response is checked at least once (or in an explicit allowlist), all 16 migration versions upgrade with data intact, coverage ratchet stays green with raised floors.
3. **A-27 · Dashboard performance and keyboard (A-E14, A-E15, A-I20, A-I19)** · effort M. Memoize/push updates per card, batch frames with `requestAnimationFrame`, pause rendering on `document.hidden`; make the virtual-interface history request incremental; add keyboard reorder + reset layout; migrate matching primitives to shared components. Acceptance: measured chart frame budget (`≤ 4 ms/frame` at 8 series), one React commit per frame, no visible updates in a hidden tab; toggle requests only new interfaces; keyboard-only reorder/reset persisted and covered in `keyboard.spec.ts`; dashboard axe clean.
4. **A-28 · Mobile and visual regression (A-M17)** · effort M. Add Playwright projects at 1280×720 and 390×844 with screenshots of dashboard/files/alerts/appearance/login; run axe and the Tab walk at mobile width; add a small visual baseline diff check. Acceptance: no horizontal scroll at 390 px on all pages, axe clean on both viewports, CI fails on an unexpected screenshot diff.

**Wave 2 — 1.0 release gate (needs the VM lab; about 4–6 weeks of one developer)**

- **A-01/A-04 · VM lab, package signing and upgrade path (A-M01, A-M02, A-M14):** build the self-hosted runner and nightly workflow; publish the apt repository with a key; execute clean install → upgrade → rollback and `postrm` per distro; run `systemd-analyze verify/security`, AppArmor checks, the two-user file isolation, real ZFS/Samba/Docker/VMs, Chromium/Playwright and the 24 h soak; record an independent security review and capture screenshots/demo video. Acceptance: every checkbox in [RELEASE.md](RELEASE.md) has a command and output; the nightly run stores logs; no open high/critical finding. This is the only path from **64 % gate** toward 100 %.

**Wave 3 — product gaps for 1.1 (after the gate, about 8–10 weeks total)**

- **A-06 · Add-on platform (A-M04/A-M05):** reverse proxy + SSO, manifest config form, port allocation/conflicts, SSE logs, signed catalogue. Acceptance in A.17.4.
- **A-07 · Storage completion (A-M06/A-M07):** SMART short/long test jobs, pool replace/import, `zpool` JSON with text fallback, quotas/compression panel. Acceptance in A.17.4.
- **A-08 · Virtual Machines (A-M08):** snapshots, autostart, session-bound VNC proxy, extra disks, cloud-init. Acceptance in A.17.4.
- **A-09/A-11/A-12:** per-rule alert thresholds/silence, persisted terminal tab titles plus the `systemd-run --pty` spawner (TD-033), ACME (S-5), HIBP and PAM decision. Each has the acceptance already listed in its wave 2 row and in A.17.4.
- **A-M18 · API hardening:** `Idempotency-Key` on retryable POSTs and `ETag`/`If-Match` on mutable resources; acceptance in A.17.4.

**Rules for the next pass:** keep the scorecard method (build + vet + lint + tests + coverage + bundle + contract diff + one browser pass on clean `node_modules`); do not close an item without the command in its acceptance line; update this file and `docs/status.yaml` through `make status`; keep the VM-lab items open until a real-host transcript exists.

### A.18 Eleventh pass, 2026-12-17 — close the A.17 gaps that need no VM lab

| Item | What changed | Evidence |
|---|---|---|
| A-I17 | `TestMain` in `internal/api/contract_coverage_test.go` wraps every handler built by `New` with a contract checker, so every JSON 2xx response of the API suite is validated against `api/openapi.yaml`; 27 operations that need a fixture or a host resource stay in `contractAllowlist` with a reason; the contract fixture now validates 18 responses; the CI `go` job prints the covered/total count | `go test -v ./internal/api`: `contract: 77/104 documented JSON 2xx operations validated, 27 allowlisted` |
| A-I18 | `TestUpgradeFromEverySchemaVersion` in `internal/db/db_test.go` builds a database at every schema version 0001–0016 with seeded rows, upgrades to current, checks the rows and constraints and the pre-migration backup; a broken next migration fails the test | `go test ./internal/db` |
| A-I19 | `MetricCard` in `dashboard/widgets.tsx` wraps the shared `Card`; shared `Gauge` gains `role="meter"`, `max` and `children`; `StatTile` gains a `plain` variant; `CoreHeatGrid` gains `label`/`titles` and a contrast-safe text colour for mid/warm cells; dashboard cards use the shared primitives | `npm run typecheck`, `npm test` 121/121, axe clean on the dashboard in both themes and viewports |
| A-I03 | Table tests for `internal/priv` (helper client), `internal/identity` (SQL store), `internal/shares` (renderer branches), `internal/backup` (restore errors) and `internal/metrics` (parser); floors raised in `coverage-baseline.txt` | `bash scripts/check-coverage.sh`: total 73.7 %, `priv` 88.9 %, `identity` 91.0 %, `backup` 78.4 %, `shares` 95.7 %, `metrics` 82.5 % |
| A-M17 | Playwright projects `desktop` (1280×720) and `mobile` (390×844); `web/e2e/visual.spec.ts` with five baselines (dashboard, files, alerts, appearance, login) per viewport and a horizontal-scroll check on every page; axe and the keyboard walk run at both widths; the theme switch in the axe spec uses the Appearance page select, which is visible at every width | `npx playwright test`: 45 cases pass (9 smoke, 4 axe scans, 20 keyboard, 12 visual) |
| A-M18 | `Idempotency-Key` on POST `/api/v1/*` except `/auth/*` (24 h in-memory cache, replay with `Idempotency-Replayed: true`, `409 idempotency-conflict` on a different body, `422 validation` on a bad key, 5xx not cached); strong `ETag` on GET and `If-Match` on PUT/PATCH/DELETE for `/me/preferences`, `/settings/notifications` and `/settings/smtp` (`412 precondition-failed` on stale) | `go test ./internal/api` (`hardening_test.go`); `docs/API.md` §1 |

**Scorecard after this pass:** Core platform 86 → 88 % (contract coverage and API hardening), Dashboard 89 → 91 % (shared primitives, axe clean at phone width), Frontend platform 82 → 84 % (no duplicated dashboard primitives, visual baselines), UX/accessibility/i18n 83 → 86 % (mobile axe, keyboard and visual baselines, no horizontal scroll at 390 px), Tests & QA 79 → 84 % (73.7 % coverage, 77/104 contract operations validated, 16 migration upgrades, 121 web tests, 45 browser cases). **Overall 87 %. Feature work 83 %. The 1.0 gate 64 %** — the VM lab, the apt repository and the real ZFS/Samba/Docker runs are still untouched. The table in [A.2](#a2-scorecard) is generated from `docs/status.yaml`.

**Still open:** the VM-lab items (A-M01/A-01, A-M04–A-M08, A-M03/A-M15, A-M14), A-04/A-M02 (apt repository), A-09, A-11, A-12, and the remaining A.17 items A-I16, A-I21, A-E15, A-E16, A-E17. Wave 1 items 2, 3 (the A-I19 part) and 4 of A.17.7 are closed; A-25 and the rest of A-27 stay open.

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

### P1 — Core spine, authentication and remote access · `v0.1.0` — **status: 1a–1d ✅, 1e ✅ (the jobs tray and `/ws/events` landed in A-20), P2 ✅ (2a–2d) — implemented and tested in a sandbox with Go 1.26 (`go.mod`); the CI workflow has never run on GitHub, and the acceptance tests in [AUTHENTICATION §11](AUTHENTICATION.md#11-acceptance-criteria-phase-1b1c) and [REMOTE-ACCESS §9](REMOTE-ACCESS.md#9-test-plan-phase-1d) still need the VM lab**
The largest security-critical phase; sub-phases are **sequential** (each builds on the previous), UI work (1e) can start in parallel after 1b's contract is merged.
- **1a Privilege spine:** `yubeos-priv` + RPC framing + method registry + audit + SQLite layer in `yubeosd` (clears TD-010) + YAML config (clears TD-009); in-process fake helper for demo; hostile-input tests.
- **1b Credentials & sessions:** credential store in the helper (Argon2id, calibration), `auth.password.*`, `setup` links + `yubeosctl user add/reset`, login/logout/me, sessions (hashed IDs, rotation, idle/absolute, origin class), CSRF + Origin checks, RBAC middleware (default-deny, already scaffolded), API tokens, audit hash chain, lockout + dummy hashing.
- **1c Second factors & devices:** TOTP (RFC 6238 vectors, replay protection), recovery codes, **WebAuthn passkeys**, challenges, **trusted devices** (rotation + reuse detection, revocation list), step-up window (`sessions.reauth_until`, checked by the API; there is no helper-verified ticket), enrollment-required flow.
- **1d Remote access:** origin classification + trusted-proxy parsing, `exposure: remote` guard rails (already enforced at config level), built-in ACME, HSTS, IP bans + global cool-down, `access.allowCidrs`, fail2ban filter, `yubeosctl lockdown` and `doctor --remote`, readiness endpoint.
- **1e Shell, login UI & Appearance:** login page (passkey first, password + 2FA, trust-device checkbox), enrollment wizard (QR, recovery codes), Security settings (devices, sessions, passkeys, tokens, remote status), theme engine + editor, i18n en/it, the jobs tray and `/ws/events` (delivered after the first pass, closed in A-20); themes and preferences go through `me/preferences`, not `/appearance/*`.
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
**Delivered:** `internal/files` (per-root `os.Root` jail, no symlink escape, paged listing, atomic upload via temp+rename, mkdir/rename/delete, streamed ZIP), `/files/*` handlers, `/files` page (breadcrumb, selection, multi-upload with overwrite confirmation, download links with `Range`, ZIP of the selection), en/it strings. Reads and writes are now handed to the per-user file worker (stage 3, below), so the kernel enforces the caller's account. Both units run with `ProtectSystem=strict`/`ProtectHome=yes`, so the roots must be in `ReadWritePaths=`: the drop-in is generated from `files.roots` for **`yubeos-priv.service`** (the unit that runs the worker), by `yubeosctl dropin`, `postinst` and the `doctor` check; real-systemd behaviour still needs the VM lab (TD-022). `os.Root` stays as the in-process jail for the paths the daemon still reads (ZIP download) and for `--demo`. As-built notes: [files §6](modules/files.md#6-as-built-notes-phase-4).
**Open:** two-user kernel permission test and p95 on 10 k entries in the VM lab (S-2 pass criteria). The application-level per-user filter (Item 7 stage 1) is implemented: roots carry Linux groups, the API refuses a hidden root before touching the disk and a `ro` root refuses writes.
**DoD:** [files §5](modules/files.md#5-acceptance-criteria-phase-4); two-user permission test.

### P5 — Storage · `v0.5.0` — **status: 5a, 5b (read), 5c and 5d (plan/create/scrub/destroy/export) implemented; 5e implemented, real-ZFS acceptance open**
- **5a Disks (read-only):** inventory + by-id identity + SMART read + UI list/detail/hover. *Fixtures from ≥ 3 real machines.*
- **5b Metadata & health:** alias/tags, system tags, SMART tests (job), health verdicts, dashboard disk widgets linked.
- **5c Pools (read-only):** `zpool list/status` text parsers (the 2.3 JSON format was planned but is not implemented), datasets read-only, UI.
- **5d Pools (write):** plan → create → scrub → replace → export; destroy with step-up; VM tests with virtual disks.
- **5e Datasets & snapshots:** CRUD, quotas, snapshot policies, rollback.
**Delivered:** `internal/storage` (sysfs inventory, SMART read, `zpool list/status` text parsers, dataset listing, alias/tag metadata in SQLite, plan → confirm with a server-side plan store, scrub, destroy guarded by name confirmation + step-up) with a `Mock` backend used by `--demo`; `/storage/*` handlers; `/disks` page (inventory, aliases, pool health/scrub, datasets). The write paths go through `yubeos-priv` (`storage.pool.create|scrub|destroy`): the packaged `yubeosd` runs as `yubeos` with only `CAP_NET_BIND_SERVICE` and cannot open `/dev/zfs`, so the helper rebuilds the command from a validated intent ([storage §8](modules/storage.md#8-as-built-notes-phase-5)). As-built notes and the parser fixture list: [storage §8](modules/storage.md#8-as-built-notes-phase-5).
**Open:** 5d replace and import, real-ZFS acceptance of 5e (the dataset/snapshot paths are implemented and unit-tested on the mock), virtual-disk VM tests (TD-007), multi-distro `zpool status` fixtures (S-4).
**DoD:** [storage §7](modules/storage.md#7-acceptance-criteria) 5a/5d criteria; pool creation is unreachable without a plan and every destructive action needs step-up (destroy: typed name + step-up, no plan).

### P6 — Sharing · `v0.6.0` — **status: implemented (renderer, apply, drift, UI, install-time include, SMB passwords); Windows-client acceptance open**
Samba renderer + `testparm` validation + reload, NFS exports, share UI, service control, drift detection, SMB user mapping.
**Delivered:** `internal/shares` (validated share model, deterministic `smb.conf`/`exports` rendering with a managed-file header, drift detection against the files on disk, SQLite store, service layer), privileged `shares.smb` / `shares.nfs` / `shares.status` methods running `testparm` and `exportfs`, `/shares*` handlers, `/sharing` page with drift chips and "apply". As-built notes: [storage §9](modules/storage.md#9-as-built-notes-phase-6-sharing). The two install-time pieces are now in place: the `postinst` adds `include = /etc/samba/yubeos.conf` (`yubeos-samba-include`) and each user sets an SMB password from the Sharing page (`samba.setpassword`/`samba.userstatus`). The unit and AppArmor profile allow `/etc/exports.d` and `/var/lib/samba`.
**Open:** Windows-client acceptance and reboot persistence in the VM lab.
**DoD:** Windows client mounts/reads/writes per ACL; drift scenario handled; reboot persistence.

### P7 — Add-ons · `v0.7.0` — **status: 7a, 7b and the catalogue/manifest UI implemented; 7c proxy and signing open**
7a manifest schema + validator + local catalogue · 7b compose lifecycle jobs via helper (install/start/stop/update/rollback/remove) · 7c reverse proxy + sidebar entries · 7d signed official catalogue + permission review UI.
**Delivered:** `internal/addons` (manifest loading/validation against `schemas/addon.schema.json`, catalogue with categories and installed state, lifecycle action allow-list), privileged `compose.lifecycle` restricted to `/var/lib/yubeos/addons` with per-action argument validation, `/addons/catalog`, `/addons/{id}/manifest`, `/addons/{id}/action`, `DELETE /addons/{id}` (+`deleteData`), `/addons` page with install/start/stop/remove and a permission confirmation. As-built notes: [addons §6c](modules/addons.md#6c-implemented-lifecycle-and-catalogue).
**Open:** permission review from the signed manifest, rollback/update **jobs** (the actions themselves and the **Roll back** button are in place), reverse proxy (TD-006), signature enforcement end-to-end.
**DoD:** [addons §7](modules/addons.md#7-acceptance-criteria-phase-7).

### P8 — Repo-Papers · `v0.8.0` (may run in parallel with P7) — **status: implemented (snapshots, ranking, topics, UI, admin Sources panel)**
Sources + scheduler + cache → repo snapshots & ranking → papers ranking → topics → UI → Sources page.
**Delivered:** `internal/repopapers` (GitHub/arXiv/HF parsers, snapshot store, deterministic ranking with cold-start handling, topic filters, saved/hidden/read state, offline cache), a 6 h refresh loop that never blocks a request, `/repopapers/*` handlers, `/repo-papers` page with windows, topic filter, tabs and per-item actions. As-built notes: [repo-papers §8](modules/repo-papers.md#8-as-built-notes-phase-8).
**Open:** per-source rate-limit telemetry and real-network snapshot quality (TD-008). The admin Sources panel shipped 2026-12-07: each source's last fetch and last error, fetched only when opened. **2026-12-08:** each source can be switched on or off from that panel (`PATCH /repopapers/sources`, stored in `rp_source_state`); a disabled source is skipped by the next refresh and the cached items stay.
**DoD:** [repo-papers §7](modules/repo-papers.md#7-acceptance-criteria-phase-8).

### P9 — Hardening & Release · `v1.0.0` — **status: packaging, hardening config, soak script and checklist in place; VM/repo items open**
Packaging (`.deb`, apt repo, installer, upgrade/rollback tested), AppArmor, full security review ([CODE-REVIEW](engineering/CODE-REVIEW.md) pass over privileged code), pen-test checklist, load/soak tests, docs site, screenshots, demo video, issue triage, tech-debt burn-down ([TECH-DEBT](engineering/TECH-DEBT.md)), 1.0 changelog.
**Delivered so far:** `scripts/build-deb.sh` + `make deb` (conffile config, sysusers, both units, AppArmor profile, maintainer scripts), `packaging/apparmor/usr.libexec.yubeos.yubeos-priv`, `SystemCallFilter`/capability set/`ReadWritePaths` in `yubeos-priv.service`, `scripts/soak.sh` + `make soak`, the checklist in [RELEASE](RELEASE.md). The units now match the features they host for the file roots (generated `ReadWritePaths` drop-in) and for `zpool` (writes through the helper); the terminal still runs inside the helper's sandbox, so `sudo`, `$HOME` and the network are unavailable there (P3 notes, Item 4).
**Delivered 2026-12-06:** `.github/workflows/release.yml` (tests, `make build`, `.deb`, CycloneDX SBOM generated from `go.mod`/`package-lock.json` by `scripts/sbom.py`, `SHA256SUMS`, `install.sh`, GitHub release on a `v*` tag), `scripts/install.sh` (checksum-verified install), the Settings → System page, the audit log viewer (`GET /audit` + `/audit`, Item 12) with its unit-log tab (`GET /system/logs`, `logs.journal`), and health alerts (Item 5: `internal/health`, migration `0013`, the dashboard inbox, the webhook channel and `GET|PUT /settings/notifications`).
**Open:** apt repository and signature/attestation (Item 13), VM-lab acceptance (S-2/S-3/S-4, TD-007/TD-022/TD-031/TD-038/TD-040/TD-041), screenshots, demo video, independent security review (an author self-review is recorded in [CODE-REVIEW §8](engineering/CODE-REVIEW.md#8-10-review-pass-2026-12-07)), and the release notes' VM-lab results. The 2026-12-12 audit ([A.2](#a2-scorecard)) puts this phase at ~55 %: wave 1 of that plan is the release gate. The build-and-package half of the [release gate](RELEASE.md) was executed on 2026-12-07: `make lint`, `make test`, `make build`, `make deb`, `dpkg-deb --info/--contents` and the hostile-input suite, all green. The web half was red from the Dependabot merges of 2026-12-11 until wave 0 closed it on 2026-12-12 (`npm ci`, lint, tests, build and the new bundle budget all pass).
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
**Delivered 2026-12-06.** `internal/health` (six rules over the snapshot `storage.Service` already produces: pool health, pool capacity, pool data errors, dataset capacity, SMART, disk temperature; one row per `(rule, subject)` behind a partial unique index, `open → acknowledged → resolved`, silence 1–168 h, resolved history bounded to 500 rows), migration `0013_alerts.sql`, a five-minute poller in `yubeosd` (immediate first run, partial snapshots never resolve an alert), the webhook channel with a minimum severity, two retries and a JSON event, `GET /alerts`, `POST /alerts/check`, `POST /alerts/{id}/ack`, `POST /alerts/{id}/silence`, `GET|PUT /settings/notifications` (admin, step-up for the channel; the URL is never returned, audited or logged), the dashboard inbox card and the Settings → System channel card, en/it strings, OpenAPI schemas, tests at the rule, store, delivery and handler layers. As-built notes: [health](modules/health.md). **Mail channel delivered 2026-12-07:** `GET|PUT /settings/smtp` (admin, step-up to write) with host, port, sender, 1–10 recipients, optional credentials, `starttls|tls|none`, its own minimum severity, two retries, an RFC 2047 subject and a base64 UTF-8 body, migration `0015_smtp.sql`, a Settings → System card, and tests against a fake SMTP server (severity filter, retry, CRLF/header-injection refusal, password never echoed). **Rules added 2026-12-09:** `system.load` and `system.memory` (read from `/proc`, load per core, memory from `MemAvailable`) and `backup.stale`. **Not covered:** the rules that need event sources which do not exist yet (API-token use, scrub errors) and a real relay (TD-041). New-device, account-lockout and add-on restart rules added 2026-12-09.

### Item 6 — Datasets and snapshots (P5e) · effort L · depends on TD-007 (VM lab) · **delivered 2026-12-06**
**Why.** Snapshots are the undo button and the ransomware protection of ZFS; today the UI can only list datasets. Without them "ZFS" is a storage backend, not a feature users can rely on.
**What.** Dataset create/destroy/rename, quota and compression changes, snapshot policies, rollback, single-file restore from a snapshot.
**Design.** Helper methods `storage.dataset.create|destroy|set|rename` and `storage.snapshot.create|destroy|rollback|prune`, built exactly like `storage.pool.*`: the daemon sends a validated intent, the helper rebuilds the argv from closed sets (name `pool/dataset` without `..`, quota as `size|none`, compression from the allow-list). Policies are rows (`dataset, hourly/daily/weekly, keep`) evaluated by a periodic job in `yubeosd` that computes which `yubeos-auto-<freq>-<timestamp>` snapshots to keep and calls `prune`; rollback and destroy require step-up plus the typed name, rollback also refuses while the dataset is busy. `zfs send/recv` stays out (it is replication, not snapshots).
**Where.** `internal/storage/datasets.go`, `internal/storage/snapshots.go`, `internal/privd/storage.go`, migrations for `snapshot_policies`, routes `/storage/datasets*` and `/storage/snapshots*`, `/disks` dataset panel plus a dedicated page, en/it strings, [storage §7](modules/storage.md#7-acceptance-criteria) criteria 5e.
**Acceptance.** Create a dataset with a quota, snapshot it, change a file, roll back and see the old content; a policy keeps exactly N snapshots per frequency across restarts; destroy needs the typed name and a step-up; an invalid snapshot name is refused before `zfs` runs.
**Delivered 2026-12-06.** `internal/storage/datasets.go` (validated intent, `Datasets`/`CreateDataset`/`SetDataset`/`RenameDataset`/`DestroyDataset`/`Snapshots`/`CreateSnapshot`/`DestroySnapshot`/`RollbackSnapshot`, `PrivilegedWrites`), `internal/storage/policy.go` (`snapshot_policies`, `PlanPolicy`, `PolicyRunner`), migration `0014_snapshots.sql`, eight helper methods in `internal/privd/datasets.go` that rebuild `zfs create|set|rename|destroy|snapshot|rollback` argv (no `-r` on rollback), routes `POST|PATCH|DELETE /storage/datasets`, `POST /storage/datasets/rename`, `GET|POST /storage/snapshots`, `POST /storage/snapshots/destroy|rollback`, `GET|PUT|DELETE /storage/policies` (all writes admin + step-up, destructive ones with the full name typed back), the snapshots + retention panel on `/disks`, en/it strings, OpenAPI schemas and unit tests on the mock. **Single-file restore delivered 2026-12-07:** `storage.snapshot.diff` (`zfs diff -H`) and `storage.snapshot.restore` (a copy from `<mountpoint>/.zfs/snapshot/<name>/` through a temporary file and a rename, refusing `..`, `.zfs`, directories and `/` as a mountpoint, and refusing a symlink in any component of either path — `openat2` `RESOLVE_NO_SYMLINKS`, or a per-component `O_NOFOLLOW` walk on a kernel without it — with a test for a directory swapped for a symlink between check and open) behind `GET /storage/snapshots/diff` and `POST /storage/snapshots/restore-file` (admin, step-up, the full `dataset@snapshot` typed back), a file browser in the dataset panel, and tests at the helper, service and HTTP layers. The apply policy job now also has an end-to-end handler test that saves a policy and finds the snapshot it took. **Not covered:** the real `zfs` path (no ZFS here, TD-038).

### Item 7 — Per-user file isolation · effort S–M for stage 1, L for stage 2 · depends on nothing · **stage 1 delivered 2026-12-04**
**Decision (2026-12-04): option C — hybrid.** Ship the application-level filter now and make the per-user worker the target. Option A alone cannot pass [files §5](modules/files.md#5-acceptance-criteria-phase-4) criterion 1 (two accounts) because the daemon can read everything; option B alone is the right end state but leaves every existing install with no filter at all for the weeks it takes to build the worker.
**Why.** Today every `user` sees every root of `files.roots` and every operation runs as `yubeos`: Alice can read, upload to and delete Bob's directories. The `ReadWritePaths` drop-in makes this more visible, not worse — before it, writes failed.
**Stage 1 (application filter) — delivered 2026-12-04.** `files.roots` accepts objects `{path, label, groups, mode}` next to the historical string form; a string root keeps meaning "visible to every signed-in user" (no silent lockout) and `doctor` names every such root. `internal/files` filters the root list per principal from the caller's Linux groups (`os/user`, 30 s cache, fails closed), every service method takes the caller, a hidden root answers `404` before `os.OpenRoot` runs, and `mode: ro` refuses upload/mkdir/rename/delete server-side. `readOnly` is in the `/files/roots` response, the page hides the write actions for such a root and says so when the account sees none. The `files` token scope is now enforced per route, so a `read` token cannot write (TD-021). Configuration is validated (absolute paths, Linux group names, `rw|ro`, no duplicate root or group) and the schema/OpenAPI/config example are updated; SMB shares keep their own `validUsers`/`validGroups`, so the two views can still differ until stage 2. Acceptance: `internal/files/visibility_test.go` (two accounts, hidden root indistinguishable from missing one, read-only root, stable IDs) and `internal/api/files_isolation_test.go` (handler layer and token scopes).
**Stage 3 (switch) — wired 2026-12-09.** `internal/files` now runs every operation it can through the worker: list, stat, download, upload, mkdir, rename, delete, view and save open a session for the caller's Linux account (`files.PrivWorkers` → `fsworker.spawn`), reuse it for a minute (shorter than the worker's five-minute idle exit) and keep the write-then-rename shape for uploads and saves. The access model still runs in the daemon and refuses before any call; a spawn failure is an error, never a silent fall back to the daemon's account. `ExtractZip` writes through the worker as well (the daemon reads the archive, the worker creates every folder and file), so `Archive` is the only operation left in `yubeosd` and it is read-only (TD-042). The generated `ReadWritePaths=` drop-in moved to `yubeos-priv.service` in the same change, which leaves `yubeosd` read-only inside the roots. Every call carries the request context, so a closed tab cancels the worker call instead of waiting for its timeout, and the worker path now answers about a symlink exactly as the local path does (a link, a device or a FIFO is never opened as text). The remaining acceptance work needs the VM lab: two real Linux accounts in one root and SMB/NFS agreement.
**Stage 2 (kernel isolation) — worker delivered 2026-12-08, wired 2026-12-09.** `cmd/yubeos-fsworker` is started by the helper with the user's real `Credential` (uid, gid, supplementary groups) over a socketpair, one per active session, idle-killed after 5 minutes, resolves every path with `os.Root` (openat2 semantics on Linux) relative to a root named per request, returns bulk data as descriptors over `SCM_RIGHTS`, and is covered by protocol/containment tests (ADR-0015). The remaining step is the switch: `internal/files` still runs the operations in `yubeosd`, so the kernel does not decide yet and SMB/NFS do not necessarily agree with the File Explorer.
**The four sub-decisions.**
*Visibility* — kernel-decided once stage 2 lands; until then "root → Linux group", with `$HOME` as an optional extra root. *Admin* — the administrator role sees every configured root (the owner of the machine is never locked out by a group name), while destructive actions still need the existing step-up window, time-boxed and audited; a non-admin sees a root through its own Linux groups. *Config* — objects with `groups`; the migration keeps string roots visible to all and records the `doctor` warning. *API tokens* — a token acts as its creator and never above it; enforce the scopes per route (`read` = `GET` only, `files` = the `/files/*` routes, `admin` = the admin role), which also closes the TD-021 gap.
**Consequence for the drop-in.** Writes moved from `yubeosd` to the worker, so `ReadWritePaths=` belongs to `yubeos-priv.service` and `yubeosd` is read-only inside the roots again. Done 2026-12-09 with stage 3: `yubeosctl dropin` renders `/etc/systemd/system/yubeos-priv.service.d/10-yubeos-roots.conf`, the build's `postinst` writes it, the `postrm` removes it (and the old path from an earlier install), and `doctor` checks it ([DEPLOYMENT](DEPLOYMENT.md#3-install-first-run-upgrade-rollback)).
**Where.** `internal/files` (visibility + worker client), `internal/privd/fsworker.go`, `cmd/yubeos-fsworker`, `internal/api/files_handlers.go`, config schema for `files.roots`, [ADR-0015](adr/0015-fsworker.md) addendum, `internal/privd/shares.go` containment check unchanged.
**Acceptance.** [files §5](modules/files.md#5-acceptance-criteria-phase-4) items 1 and 5 with two real Linux accounts (the open criterion), plus: a filter bypass must not leak a root the caller cannot see, and p95 listing on 10 k entries stays under 300 ms (S-2).

### Item 7b — Yubeos access management · delivered 2026-12-04
**Why.** The Linux groups of `files.roots` decide visibility for one machine owner, not for a household: handing a folder to a friend meant editing YAML, creating a Linux account and knowing the machine's group names. **What.** Yubeos groups (sets of Yubeos accounts) and rules that grant `view`, `read` or `write` on a root or on any folder inside it, inherited by everything below; the highest matching rule wins, a root that has rules is decided only by them, and a root without rules keeps the old behaviour so no installation is affected. Enforced in `internal/files` on every request (listings filtered, unshared paths `404`, writes `403`), admin-only API with step-up and audit, and a Settings → Access page to manage groups, members and permissions. The administrator role sees every root. A second list denies whole **panels** per account or group (terminal, virtual machines, repo-papers, storage, sharing, add-ons, dashboard, files, security, access), enforced in the API and reflected by the sidebar; tags (`noVm`, `noTerminal`, …) are shorthands for a denial. **Not covered:** a `noPool1` tag hides that pool from the account, SMB/NFS shares keep `validUsers`/`validGroups`, and accounts now live in Yubeos with their own argon2id password (`docs/AUTHENTICATION.md` §9.1) — what remains is per-user SMB identity and kernel-level file isolation (`docs/modules/access.md` §6).

### Item 8 — Backup and restore of Yubeos state · effort M · depends on nothing · **delivered 2026-12-06**
**Why.** A reinstall or a lost boot disk currently means recreating users, shares, disk aliases, add-on manifests and preferences by hand; the only safety net is the pre-migration copy.
**What.** A versioned, checksummed export of everything that is not user data, and a validating restore.
**Design.** `VACUUM INTO` for `yubeos.db` (already used by migrations), then a tar.gz with `manifest.json` (schema version, app version, timestamp, sha256 per member); export streams, import writes to a staging directory, verifies checksums, refuses a newer schema or an unknown member, takes a pre-restore backup, then migrates. Credentials are **not** exported: the verifier store lives in the helper and is deliberately out of reach — the manifest says so, and `--include-credentials` does not exist. Restore is admin + step-up + a typed phrase, and restarts the daemon at the end.
**Where.** New `internal/backup` (archive, verify, restore), `yubeosctl backup|restore`, `GET /system/export` (stream), `POST /system/restore` (upload), Settings section, en/it strings, [DEPLOYMENT](DEPLOYMENT.md#3-install-first-run-upgrade-rollback) runbook.
**Acceptance.** Export → wipe the state directory → import restores users, shares, aliases and preferences; a tampered archive is refused with the offending member named; a newer schema is refused; the pre-restore backup is always written before anything is replaced.
**Delivered 2026-12-06 (CLI half):** `internal/backup` (`Export` with `VACUUM INTO` + `manifest.json` format/`appVersion`/`schemaVersion`/sha256 per member, `Restore` with an allow-list, checksum and `integrity_check` validation, schema comparison and a mandatory pre-restore copy), `yubeosctl backup [--out]` and `yubeosctl restore <archive> [--restore-config] [--force]` (refuses while `systemctl is-active yubeosd`), tests for the round trip, a tampered member, an unknown member, a newer schema and the daemon guard. The archive carries the database and the configuration, never the credential store or file data. **Export over HTTP delivered 2026-12-06:** `GET /system/export` (admin) builds the same archive in a temporary file and serves it as a download, with the button in Settings → System, so a backup no longer needs a shell. **HTTP restore delivered 2026-12-06:** `POST /system/restore` (admin, step-up, multipart `archive` + `typed=restore`) runs the same validation through `backup.Stage` and writes the archive to `<state-dir>/pending-restore.tar.gz`; the next `yubeosd` start calls `backup.ApplyPending` **before** `db.Open`, so the replacement cannot race a request, keeps the pre-restore copy and moves the applied archive aside. `409` refuses an archive written by a newer schema, `422` a bad one, and the Settings → System card asks for the restart instead of claiming the restore is live. Tests cover stage/validate/apply and the handler. **Scheduled backups delivered 2026-12-09:** `backup.scheduleHours` (default 24, `0` disables) writes the same archive into `<state-dir>/backups/yubeos-<stamp>.tar.gz`, `backup.keep` (default 7) bounds the folder, each run is a job in the activity tray, and `POST /api/v1/backups` (admin) takes one now. The `backup.stale` rule closes the loop: a newest archive older than 48 h is a warning, a week is critical. **Open:** the archives sit next to the database, so copying the folder elsewhere is still the operator's job; an end-to-end run on a real install belongs to the VM lab.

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
**Doctor 2026-12-07:** `yubeosctl doctor` now also compares the database schema with the binary (`schema`: fail when the database is newer — an older package over a newer one — warn when the next start migrates it), next to the helper/account reachability, permission, Linux group/role, audit-chain, roots-writability and Samba-include checks.
**Scaffolding 2026-12-06 (not verified):** `packaging/apt/publish.sh` builds a `stable/main` `apt-ftparchive` repository from the release `.deb`s, signs `Release`/`InRelease` with the key in `APT_GPG_PRIVATE_KEY`, and ships `yubeos.list` plus a README with the publish steps (download the release assets, run the script, `rsync` the result). No workflow runs it yet: that needs the host and the key to exist first. No repository is published and no installation has been upgraded from it here: the acceptance below still needs the VM lab.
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
